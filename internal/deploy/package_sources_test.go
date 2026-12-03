package deploy

import (
	"context"
	"errors"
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
	if !slices.Equal(got, []string{indexes[1], indexes[0]}) || record.PyPIIndexSource != "auto" || record.PyPIIndex != indexes[1] {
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

// A wheel fallback followed by an unrelated failure (a mirror outage) must
// keep the normal index fallback, with the wheel restriction, instead of
// blaming the build.
func TestPrepareNativeWheelFallbackKeepsIndexFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer server.Close()
	indexes := fixtureIndexes(t, server.URL, "one", "two", "three", "four")
	root, record := fakeUVInstall(t, `case "$*" in
  pip*two*--only-binary\ bcrypt*) exit 0;;
  pip*--only-binary*) echo 'error: HTTP status server error (502 Bad Gateway)' >&2; exit 2;;
  pip*) echo '  × Failed to build `+"`bcrypt==5.1.0`"+`' >&2; exit 1;;
esac`)
	record.PyPIIndex, record.PyPIIndexSource = "", "auto"
	if err := PrepareNative(t.Context(), root, &record, io.Discard); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(filepath.Join(root, "calls.log"))
	if err != nil || strings.Count(string(calls), "pip install") != 3 || record.PyPIIndex != indexes[1] {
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

func TestPartialSamplesRankByBytes(t *testing.T) {
	for _, kind := range []string{"PyPI", "uv", "Python"} {
		t.Run(kind, func(t *testing.T) {
			const wheel = "langbot-4.11.8-py3-none-any.whl"
			slots := map[string]chan struct{}{"origin": make(chan struct{}, 1), "mirror": make(chan struct{}, 1)}
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				name := strings.Split(strings.TrimPrefix(request.URL.Path, "/"), "/")[0]
				if name == "stale" {
					http.NotFound(writer, request)
					return
				}
				if strings.HasSuffix(request.URL.Path, "/langbot/") {
					fmt.Fprintf(writer, `{"files":[{"filename":%q,"url":"/%s/%s"}]}`, wheel, name, wheel)
					return
				}
				if request.Header.Get("Range") != "bytes=0-1048575" {
					t.Error("missing sample range")
				}
				writer.Header().Set("Content-Length", "1048576")
				writer.WriteHeader(206)
				writer.(http.Flusher).Flush()
				chunk := make([]byte, 2048)
				for {
					select {
					case <-request.Context().Done():
						return
					case <-slots[name]:
						if _, err := writer.Write(chunk); err != nil {
							return
						}
						writer.(http.Flusher).Flush()
					}
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
			defer cancel()
			go func() {
				ticker := time.NewTicker(5 * time.Millisecond)
				defer ticker.Stop()
				for turn := 0; ; turn++ {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						name := "mirror"
						if turn%5 == 0 {
							name = "origin"
						}
						select {
						case slots[name] <- struct{}{}:
						default:
						}
					}
				}
			}()
			urls := []string{server.URL + "/origin", server.URL + "/mirror"}
			var got []string
			if kind == "PyPI" {
				fixtureIndexes(t, server.URL, "origin", "mirror", "stale")
				got = SelectPackageIndex(ctx, server.Client(), &Record{}, "v4.11.8", io.Discard)
			} else {
				got = rankedAssets(ctx, server.Client(), urls, kind, io.Discard)
			}
			if !slices.Equal(got, []string{urls[1], urls[0]}) {
				t.Fatalf("partial %s ranking: %v", kind, got)
			}
		})
	}
}

func TestPythonInstallFallback(t *testing.T) {
	for _, test := range []struct {
		name    string
		sources []string
		cancel  bool
		want    int
	}{
		{"github then mirror", []string{pythonGitHub, pythonMirror}, false, 2}, {"mirror then github", []string{pythonMirror, pythonGitHub}, false, 2}, {"explicit", []string{pythonMirror}, false, 1}, {"cancelled", []string{pythonGitHub, pythonMirror}, true, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var attempts []string
			err := installPython(ctx, test.sources, func(source string) error {
				attempts = append(attempts, source)
				if test.cancel {
					cancel()
				}
				if len(attempts) == 1 {
					return errors.New("download failed")
				}
				return nil
			})
			if !slices.Equal(attempts, test.sources[:test.want]) || (err == nil) != (test.want == 2) {
				t.Fatalf("attempts %v, err %v", attempts, err)
			}
		})
	}
}
