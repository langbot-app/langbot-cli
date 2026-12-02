package deploy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixtureIndexes(t *testing.T, base string, names ...string) []string {
	t.Setenv("LANGBOT_PYPI_INDEX", "")
	saved := packageIndexes
	t.Cleanup(func() { packageIndexes = saved })
	var indexes []string
	for _, name := range names {
		indexes = append(indexes, base+"/"+name)
	}
	packageIndexes = indexes
	return indexes
}

func TestPackageIndexRanking(t *testing.T) {
	const wheel = "langbot-4.11.8-py3-none-any.whl"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		source := parts[0]
		if parts[1] == "langbot" {
			switch source {
			case "error":
				w.WriteHeader(500)
			case "stale":
				fmt.Fprint(w, `{"files":[]}`)
			case "timeout":
				<-r.Context().Done()
			case "slow":
				fmt.Fprintf(w, `<a href='../files/%s#digest'>wheel</a>`, wheel)
			default:
				fmt.Fprintf(w, `{"files":[{"filename":%q,"url":"../files/%s"}]}`, wheel, wheel)
			}
			return
		}
		if r.Header.Get("Range") != "bytes=0-1048575" || parts[2] != wheel {
			t.Errorf("unexpected sample: %s, %v", r.URL.Path, r.Header.Get("Range"))
		}
		if source == "partial" {
			w.WriteHeader(403)
			return
		}
		if source == "slow" {
			time.Sleep(70 * time.Millisecond)
		}
		fmt.Fprint(w, "wheel")
	}))
	defer server.Close()
	indexes := fixtureIndexes(t, server.URL, "slow", "fast", "partial", "stale", "error", "timeout")
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	record := Record{PyPIIndex: indexes[0]}
	var report strings.Builder
	got := SelectPackageIndex(ctx, server.Client(), &record, "v4.11.8", &report)
	if !slices.Equal(got, []string{indexes[1], indexes[0], indexes[2]}) || record.PyPIIndexSource != "auto" || record.PyPIIndex != indexes[1] {
		t.Fatalf("ranked: %v; %s", got, report.String())
	}
	for _, reason := range []string{"500", "403", "deadline", "Target wheel missing"} {
		if !strings.Contains(report.String(), reason) {
			t.Errorf("missing %s in %s", reason, report.String())
		}
	}
}

func TestPackageIndexFallbackAndExplicit(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(500) }))
	defer server.Close()
	indexes := fixtureIndexes(t, server.URL, "one", "two", "three", "four")
	for _, index := range indexes[:2] {
		record := Record{PyPIIndex: index}
		if got := SelectPackageIndex(t.Context(), server.Client(), &record, "v4.11.8", io.Discard); !slices.Equal(got, indexes[:3]) || record.PyPIIndexSource != "auto" {
			t.Fatal(got)
		}
	}
	before := requests.Load()
	for _, record := range []Record{{PyPIIndex: indexes[2]}, {PyPIIndex: indexes[0], PyPIIndexSource: "explicit"}} {
		if got := SelectPackageIndex(t.Context(), server.Client(), &record, "v4.11.8", io.Discard); !slices.Equal(got, []string{record.PyPIIndex}) || record.PyPIIndexSource != "explicit" {
			t.Fatal(got)
		}
	}
	if requests.Load() != before {
		t.Fatal("explicit index triggered probes")
	}
	t.Setenv("LANGBOT_PYPI_INDEX", indexes[3])
	record := Record{PyPIIndexSource: "auto", PyPIIndex: indexes[1]}
	if got := SelectPackageIndex(t.Context(), server.Client(), &record, "v4.11.8", io.Discard); !slices.Equal(got, indexes[3:]) || record.PyPIIndexSource != "explicit" || requests.Load() != before {
		t.Fatal(got)
	}
}

func TestPrepareNativeTriesThreeIndexes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer server.Close()
	indexes := fixtureIndexes(t, server.URL, "one", "two", "three", "four")
	root, record := fakeUVInstall(t, `case "$*" in pip*three*) exit 0;; pip*) exit 2;; esac`)
	record.PyPIIndex, record.PyPIIndexSource = "", "auto"
	if err := PrepareNative(t.Context(), root, &record, io.Discard); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(filepath.Join(root, "calls.log"))
	if err != nil || strings.Count(string(calls), "pip install") != 3 || record.PyPIIndex != indexes[2] {
		t.Fatalf("%s %v %s", calls, err, record.PyPIIndex)
	}
}

func TestPythonAssetRanking(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "" {
			t.Error("missing sample range")
		}
		if strings.HasPrefix(r.URL.Path, "/github/") {
			time.Sleep(60 * time.Millisecond)
		}
		fmt.Fprint(w, "asset")
	}))
	defer server.Close()
	suffix := "/20251120/cpython-3.12.12%2B20251120-x86_64-unknown-linux-gnu-install_only_stripped.tar.gz"
	urls := []string{server.URL + "/github" + suffix, server.URL + "/mirror" + suffix}
	got := rankedAssets(t.Context(), server.Client(), urls, "Python", io.Discard)
	if got[0] != urls[1] {
		t.Fatal(got)
	}
}
