package deploy

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSystemProxy(t *testing.T) {
	mac := parseScutil(`<dictionary> {
 ExceptionsList : <array> {
  0 : *.lan
 }
 HTTPEnable : 1
 HTTPProxy : localhost
 HTTPPort : 7890
 HTTPSEnable : 1
 HTTPSProxy : localhost
 HTTPSPort : 7890
 SOCKSEnable : 1
 SOCKSProxy : localhost
 SOCKSPort : 1080
 ExcludeSimpleHostnames : 1
}`)
	win := parseInternetSettings(`ProxyEnable   REG_DWORD   0x1
 ProxyServer    REG_SZ    http=localhost:7890;https=localhost:7890;socks=localhost:1080
 ProxyOverride REG_SZ *.lan;<local>`)
	if mac != win || mac.http != "http://localhost:7890" || mac.https != mac.http || mac.all != "socks5://localhost:1080" {
		t.Fatalf("mac=%+v win=%+v", mac, win)
	}
	mac.bypass += ",env.test"
	client := mac.client(nil)
	for host, want := range map[string]string{"packages.test": "via proxy localhost:7890", "intranet": "direct", "packages.lan": "direct", "env.test": "direct"} {
		if want == "direct" {
			want = i18n.Human("direct")
		} else {
			want = fmt.Sprintf(i18n.Human("via proxy %s"), "localhost:7890")
		}
		if got := sourceRoute(client, "https://"+host); got != want {
			t.Errorf("%s: %s", host, got)
		}
	}
	listener := httptest.NewServer(nil)
	listener.Close()
	var report strings.Builder
	config := (sourceProxy{https: listener.URL}).available(t.Context(), "", &report)
	if config.bypass != "*" || config.https != "" || !strings.Contains(report.String(), strings.TrimPrefix(listener.URL, "http://")) {
		t.Fatalf("%+v %s", config, report.String())
	}
}

func TestPartialThroughputBeatsCompletedSample(t *testing.T) {
	complete := sourceProbe{bytes: 1 << 20, elapsed: 4 * time.Second}
	partial := sourceProbe{rank: listedOnly, bytes: 1 << 19, elapsed: time.Second, err: context.DeadlineExceeded}
	if partial.throughput() <= complete.throughput() {
		t.Fatal("faster partial sample lost")
	}
	partial.err = io.ErrUnexpectedEOF
	if partial.throughput() != 0 {
		t.Fatal("broken transfer ranked as usable")
	}
}

func TestDesktopProxyModes(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://desktop.test:7890")
	t.Setenv("NO_PROXY", "localhost,127.0.0.1,::1")
	t.Setenv("LBCTL_SYSTEM_PROXY", "")
	explicit := detectSourceProxy(t.Context(), io.Discard)
	if explicit.http != "http://desktop.test:7890" || explicit.bypass != "localhost,127.0.0.1,::1" {
		t.Fatal("explicit proxy not retained")
	}
	t.Setenv("LBCTL_SYSTEM_PROXY", "off")
	direct := detectSourceProxy(t.Context(), io.Discard)
	if direct != (sourceProxy{bypass: "*"}) {
		t.Fatal("off must override explicit settings")
	}
	core := NativeEnvironment(Record{})
	for _, entry := range core {
		name, _, _ := strings.Cut(entry, "=")
		if proxyVariable(name) {
			t.Fatal("Core inherited " + name)
		}
	}
	if !strings.Contains(strings.Join(direct.childEnv(core), "\n"), "NO_PROXY=*") {
		t.Fatal("missing uv bypass")
	}
}

func TestSourceProxyE2E(t *testing.T) {
	uv, err := exec.LookPath("uv")
	if err != nil {
		t.Skip("requires uv")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("requires python3")
	}
	const wheel = "langbot-4.11.8-py3-none-any.whl"
	var body bytes.Buffer
	archive := zip.NewWriter(&body)
	for name, value := range map[string]string{"METADATA": "Metadata-Version: 2.1\nName: langbot\nVersion: 4.11.8\n", "WHEEL": "Wheel-Version: 1.0\nRoot-Is-Purelib: true\nTag: py3-none-any\n", "RECORD": ""} {
		entry, err := archive.Create("langbot-4.11.8.dist-info/" + name)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprint(entry, value)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/langbot/") {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<a href="../%s">%s</a>`, wheel, wheel)
			return
		}
		w.Write(body.Bytes())
	}))
	defer origin.Close()
	var uvHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.IsAbs() {
			t.Error("not a proxy request")
			return
		}
		if strings.HasPrefix(r.UserAgent(), "uv/") && strings.HasPrefix(r.URL.Path, "/fast/") {
			uvHits.Add(1)
		}
		resp, err := http.Get(origin.URL + r.URL.Path)
		if err != nil {
			t.Error(err)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		if strings.HasPrefix(r.URL.Path, "/slow/") {
			for {
				_, err := io.CopyN(w, resp.Body, 64)
				if err != nil {
					break
				}
				w.(http.Flusher).Flush()
				time.Sleep(15 * time.Millisecond)
			}
			return
		}
		io.Copy(w, resp.Body)
	}))
	defer proxy.Close()
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy", "UV_INDEX", "UV_EXTRA_INDEX_URL"} {
		t.Setenv(key, "")
	}
	t.Setenv("ALL_PROXY", proxy.URL)
	t.Setenv("TEST_PROXY", proxy.URL)
	t.Setenv("TEST_UV", uv)
	t.Setenv("TEST_PYTHON", python)
	t.Setenv("TEST_TARGET", t.TempDir())
	indexes := fixtureIndexes(t, "http://packages.test", "slow", "fast")
	root, record := fakeUVInstall(t, `if [ "$1" = pip ]; then
 test "$all_proxy" = "$TEST_PROXY" || exit 7
 exec "$TEST_UV" --no-config --no-cache pip install --no-deps --python "$TEST_PYTHON" --target "$TEST_TARGET" --allow-insecure-host packages.test --index-url "$6" "$7"
 fi`)
	record.PyPIIndexSource = "auto"
	var report strings.Builder
	if err := PrepareNative(t.Context(), root, &record, &report); err != nil {
		t.Fatalf("%s: %v", report.String(), err)
	}
	if record.PyPIIndex != indexes[1] || uvHits.Load() == 0 {
		t.Fatalf("%s; uv requests: %d", report.String(), uvHits.Load())
	}
	if _, err := os.Stat(os.Getenv("TEST_TARGET") + "/langbot-4.11.8.dist-info/METADATA"); err != nil {
		t.Fatal(err)
	}
	t.Log(report.String())
}

func TestHostedSystemProxy(t *testing.T) {
	endpoint := os.Getenv("LBCTL_TEST_PROXY")
	if endpoint == "" {
		t.Skip("requires system proxy fixture")
	}
	listener, err := net.Listen("tcp", endpoint)
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); http.NotFound(w, r) })}
	go server.Serve(listener)
	defer server.Close()
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "UV_INDEX", "UV_INDEX_URL", "UV_EXTRA_INDEX_URL", "LBCTL_SYSTEM_PROXY"} {
		t.Setenv(key, "")
		t.Setenv(strings.ToLower(key), "")
	}
	t.Setenv("UV_HTTP_RETRIES", "0")
	t.Setenv("UV_HTTP_TIMEOUT", "4")
	t.Setenv("UV_NO_CONFIG", "1")
	address := "http://lbctl-test.invalid/simple"
	run := func(env []string, index string) {
		command := exec.Command("uv", "--no-cache", "pip", "compile", "--python", os.Getenv("LBCTL_TEST_PYTHON"), "--index-url", index, "-")
		command.Stdin = strings.NewReader("lbctl-test-missing\n")
		command.Env = env
		if output, err := command.CombinedOutput(); err == nil {
			t.Fatalf("missing package resolved: %s", output)
		} else {
			t.Logf("uv: %s", output)
		}
	}
	// The baseline distinguishes a genuine OS proxy from an unused fixture.
	run(os.Environ(), address)
	if hits.Load() == 0 {
		t.Fatal("uv did not consult OS proxy")
	}
	config := detectSourceProxy(t.Context(), io.Discard)
	if config.http != "http://"+endpoint {
		t.Fatalf("system HTTP proxy not detected: %q", config.http)
	}
	before := hits.Load()
	run(config.childEnv(NativeEnvironment(Record{})), address)
	if hits.Load() == before {
		t.Fatal("uv did not use resolved proxy")
	}
	t.Setenv("LBCTL_SYSTEM_PROXY", "off")
	before = hits.Load()
	config = detectSourceProxy(t.Context(), io.Discard)
	env := config.childEnv(NativeEnvironment(Record{}))
	run(env, address)
	var directHits atomic.Int32
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { directHits.Add(1); http.NotFound(w, r) }))
	defer direct.Close()
	run(env, direct.URL)
	if hits.Load() != before || directHits.Load() == 0 {
		t.Fatalf("off: proxy requests=%d, direct requests=%d", hits.Load()-before, directHits.Load())
	}
}
