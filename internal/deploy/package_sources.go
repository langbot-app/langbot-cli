package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/progress"
	"golang.org/x/net/html"
)

var packageIndexes = []string{
	"https://pypi.org/simple", "https://mirrors.aliyun.com/pypi/simple", "https://pypi.tuna.tsinghua.edu.cn/simple",
	"https://mirrors.cloud.tencent.com/pypi/simple", "https://repo.huaweicloud.com/repository/pypi/simple",
}

const (
	sampled = iota
	listedOnly
	unavailable
)

type sourceProbe struct {
	source  string
	rank    int
	bytes   int64
	elapsed time.Duration
	err     error
}

func probeSources(ctx context.Context, budget time.Duration, sources []string, probe func(context.Context, string) sourceProbe) []sourceProbe {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	results := make([]sourceProbe, len(sources))
	var group sync.WaitGroup
	for index, source := range sources {
		group.Go(func() {
			start := time.Now()
			result := probe(ctx, source)
			result.source, result.elapsed = source, time.Since(start)
			results[index] = result
		})
	}
	group.Wait()
	sort.SliceStable(results, func(left, right int) bool {
		a, b := results[left], results[right]
		return a.throughput() > b.throughput()
	})
	return results
}

func (probe sourceProbe) throughput() float64 {
	if probe.rank == unavailable || (probe.err != nil && !errors.Is(probe.err, context.DeadlineExceeded)) || probe.elapsed <= 0 {
		return 0
	}
	return float64(probe.bytes) / probe.elapsed.Seconds()
}

func sampleAsset(ctx context.Context, client *http.Client, address string) sourceProbe {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return sourceProbe{rank: unavailable, err: err}
	}
	req.Header.Set("Range", "bytes=0-1048575")
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return sourceProbe{rank: listedOnly, err: err}
		}
		return sourceProbe{rank: unavailable, err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 206 {
		return sourceProbe{rank: unavailable, err: fmt.Errorf("HTTP %d", resp.StatusCode)}
	}
	size, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if size == 0 && err == nil {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return sourceProbe{rank: listedOnly, bytes: size, err: err}
	}
	return sourceProbe{rank: sampled, bytes: size}
}

func wheelAddress(ctx context.Context, client *http.Client, index, version string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, index+"/langbot/", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.pypi.simple.v1+json, text/html;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	name := "langbot-" + strings.TrimPrefix(version, "v") + "-py3-none-any.whl"
	var href string
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		var page struct {
			Files []struct{ Filename, URL string }
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return "", err
		}
		for _, file := range page.Files {
			if file.Filename == name {
				href = file.URL
				break
			}
		}
	} else {
		tokens := html.NewTokenizer(bytes.NewReader(body))
		for href == "" {
			kind := tokens.Next()
			if kind == html.ErrorToken {
				break
			}
			if kind != html.StartTagToken {
				continue
			}
			token := tokens.Token()
			if token.Data != "a" {
				continue
			}
			for _, attr := range token.Attr {
				if attr.Key == "href" {
					target, err := url.Parse(attr.Val)
					if err == nil && path.Base(target.Path) == name {
						href = attr.Val
						break
					}
				}
			}
		}
	}
	if href == "" {
		return "", errors.New(i18n.T("Target wheel missing"))
	}
	target, err := resp.Request.URL.Parse(href)
	if err != nil {
		return "", err
	}
	return target.String(), nil
}

func SelectPackageIndex(ctx context.Context, client *http.Client, record *Record, version string, out io.Writer) []string {
	return selectPackageIndex(ctx, client, nil, record, version, out)
}

func selectPackageIndex(ctx context.Context, client *http.Client, proxy *sourceProxy, record *Record, version string, out io.Writer) []string {
	if record.PyPIIndexSource == "" {
		record.PyPIIndexSource = "auto"
		if record.PyPIIndex != "" && record.PyPIIndex != packageIndexes[0] && record.PyPIIndex != packageIndexes[1] {
			record.PyPIIndexSource = "explicit"
		}
	}
	if record.PyPIIndexSource == "explicit" {
		return []string{record.PyPIIndex}
	}
	if index := os.Getenv("LANGBOT_PYPI_INDEX"); index != "" {
		record.PyPIIndex, record.PyPIIndexSource = index, "explicit"
		return []string{index}
	}
	if proxy == nil {
		config := detectSourceProxy(ctx, out)
		proxy = &config
	}
	client = proxy.client(client)
	defer client.CloseIdleConnections()
	started := time.Now()
	probes := probeSources(ctx, 8*time.Second, packageIndexes, func(ctx context.Context, index string) sourceProbe {
		asset, err := wheelAddress(ctx, client, index, version)
		if err != nil {
			return sourceProbe{rank: unavailable, err: err}
		}
		return sampleAsset(ctx, client, asset)
	})
	var indexes []string
	var report strings.Builder
	for _, probe := range probes {
		fmt.Fprintf(&report, "PyPI %s %s: %d ms, %d B", probe.source, sourceRoute(client, probe.source), probe.elapsed.Milliseconds(), probe.bytes)
		if probe.err != nil {
			fmt.Fprintf(&report, " (%v)", probe.err)
		}
		fmt.Fprintln(&report)
		if probe.throughput() > 0 && len(indexes) < 3 {
			indexes = append(indexes, probe.source)
		}
	}
	if len(indexes) == 0 {
		indexes = packageIndexes[:3]
	}
	record.PyPIIndex = indexes[0]
	fmt.Fprintf(&report, i18n.Human("%s source probes: %d ms")+"\n", "PyPI", time.Since(started).Milliseconds())
	fmt.Fprintf(&report, i18n.Human("Selected PyPI index: %s"), record.PyPIIndex)
	fmt.Fprintln(out, report.String())
	progress.Info(ctx, strings.Split(report.String(), "\n"))
	return indexes
}

func rankedAssets(ctx context.Context, client *http.Client, addresses []string, kind string, out io.Writer) []string {
	started := time.Now()
	results := probeSources(ctx, 1800*time.Millisecond, addresses, func(ctx context.Context, address string) sourceProbe {
		return sampleAsset(ctx, client, address)
	})
	var ordered []string
	for _, result := range results {
		fmt.Fprintf(out, "%s %s %s: %d ms, %d B\n", kind, result.source, sourceRoute(client, result.source), result.elapsed.Milliseconds(), result.bytes)
		if result.throughput() > 0 {
			ordered = append(ordered, result.source)
		}
	}
	for _, address := range addresses {
		if !slices.Contains(ordered, address) {
			ordered = append(ordered, address)
		}
	}
	fmt.Fprintf(out, i18n.Human("%s source probes: %d ms")+"\n", kind, time.Since(started).Milliseconds())
	return ordered
}
