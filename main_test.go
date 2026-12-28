package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	lua "github.com/sberk42/fritzbox_exporter/fritzbox_lua"
)

// set for child processes, which execute main instead of the tests
const envRunMain = "FRITZBOX_EXPORTER_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(envRunMain) != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runMain executes main in a child process and returns exit code and output
func runMain(t *testing.T, files map[string]string, args ...string) (int, string) {
	t.Helper()

	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	// an unsupported scheme fails without network access, flags given later take precedence
	cmd := exec.Command(exe, append([]string{"-gateway-url", "ftp://127.0.0.1", "-gateway-luaurl", "ftp://127.0.0.1"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{envRunMain + "=1"} // flags are also read from the environment, so do not inherit it

	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), string(out)
}

func TestExitCode(t *testing.T) {
	const noLuaMetrics = `{"labelRenames":[],"metrics":[]}`

	tests := []struct {
		name    string
		files   map[string]string
		args    []string
		want    int
		wantLog string
	}{
		{name: "invalid gateway URL", args: []string{"-gateway-url", "http://[::1"}, want: 1, wantLog: "invalid URL"},
		{name: "invalid lua URL", args: []string{"-gateway-luaurl", "http://[::1"}, want: 1, wantLog: "invalid LUA URL"},
		{name: "metrics file missing", want: 1, wantLog: "error reading metric file"},
		{name: "metrics file invalid", files: map[string]string{"metrics.json": "{"}, want: 1, wantLog: "error parsing JSON"},
		{name: "lua metrics file missing", files: map[string]string{"metrics.json": "[]"}, want: 1, wantLog: "error reading lua metric file"},
		{name: "lua metrics file invalid", files: map[string]string{"metrics.json": "[]", "metrics-lua.json": "{"}, want: 1, wantLog: "error parsing lua JSON"},
		{name: "lua rename regex invalid", files: map[string]string{"metrics.json": "[]", "metrics-lua.json": `{"labelRenames":[{"matchRegex":"("}]}`},
			want: 1, wantLog: "error compiling lua rename regex"},
		{name: "listen address invalid", files: map[string]string{"metrics.json": "[]", "metrics-lua.json": noLuaMetrics},
			args: []string{"-listen-address", "127.0.0.1:invalid"}, want: 1, wantLog: "invalid"},
		{name: "test without gateway", args: []string{"-test"}, want: 1, wantLog: "cannot load services"},
		{name: "testLua file missing", args: []string{"-testLua"}, want: 1, wantLog: "can not read luaTest.json"},
		{name: "testLua file invalid", files: map[string]string{"luaTest.json": "{"}, args: []string{"-testLua"}, want: 1, wantLog: "can not parse luaTest JSON"},
		{name: "testLua failed", files: map[string]string{"luaTest.json": `[{"path":"data.lua"},{"path":"data.lua"}]`}, args: []string{"-testLua"},
			want: 1, wantLog: "2 of 2 lua tests failed"},
		{name: "testLua successful", files: map[string]string{"luaTest.json": "[]"}, args: []string{"-testLua"}, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, out := runMain(t, tt.files, tt.args...)
			if got != tt.want {
				t.Errorf("got exit code %d, want %d", got, tt.want)
			}
			if !strings.Contains(out, tt.wantLog) {
				t.Errorf("output does not contain %q:\n%s", tt.wantLog, out)
			}
		})
	}
}

func setFlag[T any](t *testing.T, flag *T, value T) {
	t.Helper()

	old := *flag
	*flag = value
	t.Cleanup(func() { *flag = old })
}

// useTestGateway points the flags to a device with a single service, which returns the value 1
func useTestGateway(t *testing.T) {
	t.Helper()

	desc := `<root><device><serviceList><service><serviceType>test</serviceType><controlURL>/control</controlURL>` +
		`<SCPDURL>/scpd.xml</SCPDURL></service></serviceList></device></root>`
	mux := http.NewServeMux()
	mux.HandleFunc("/igddesc.xml", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, desc) })
	mux.HandleFunc("/tr64desc.xml", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, desc) })
	mux.HandleFunc("/scpd.xml", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<scpd><actionList><action><name>GetInfo</name><argumentList><argument><name>NewValue</name><direction>out</direction>`+
			`<relatedStateVariable>Value</relatedStateVariable></argument></argumentList></action></actionList>`+
			`<serviceStateTable><stateVariable><name>Value</name><dataType>ui4</dataType></stateVariable></serviceStateTable></scpd>`)
	})
	mux.HandleFunc("/control", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<NewValue>1</NewValue>") })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	setFlag(t, flagGatewayURL, srv.URL)
	setFlag(t, flagGatewayLuaURL, srv.URL)
}

func TestTestFailsIfJSONCanNotBeWritten(t *testing.T) {
	useTestGateway(t)

	setFlag(t, flagJSONOut, filepath.Join(t.TempDir(), "out.json"))
	if err := test(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	setFlag(t, flagJSONOut, filepath.Join(t.TempDir(), "missing", "out.json"))
	if err := test(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("got error %v, want %v", err, os.ErrNotExist)
	}
}

func TestCollect(t *testing.T) {
	const metric = `{"service":"test","action":"GetInfo","result":"Value","promType":"%s","promDesc":{"fqName":"test","help":"test","fixedLabels":{"nr":"%d"}}}`

	tests := []struct {
		name       string
		secondType string
		wantErr    bool
	}{
		{name: "consistent types", secondType: "GaugeValue"},
		{name: "inconsistent types", secondType: "CounterValue", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTestGateway(t)

			registry := prometheus.NewRegistry()
			setFlag[prometheus.Registerer](t, &prometheus.DefaultRegisterer, registry)
			setFlag[prometheus.Gatherer](t, &prometheus.DefaultGatherer, registry)
			setFlag(t, &metrics, nil)
			setFlag(t, &upnpCache, nil)

			file := filepath.Join(t.TempDir(), "metrics.json")
			content := fmt.Sprintf("["+metric+","+metric+"]", "GaugeValue", 1, tt.secondType, 2)
			if err := os.WriteFile(file, []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
			setFlag(t, flagMetricsFile, file)
			setFlag(t, flagDisableLua, true)
			setFlag(t, flagCollect, true)

			if err := run(); (err != nil) != tt.wantErr {
				t.Fatalf("got error %v, want error %t", err, tt.wantErr)
			}
		})
	}
}

func TestScrapesWithWrongPasswordLoginOnce(t *testing.T) {
	logins := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("response") != "" {
			logins++
		}
		fmt.Fprint(w, "<SessionInfo><SID>0000000000000000</SID><Challenge>1234</Challenge><BlockTime>0</BlockTime></SessionInfo>")
	}))
	t.Cleanup(srv.Close)

	setFlag(t, &luaCache, map[string]*luaCacheEntry{})
	setFlag(t, &luaMetrics, []*LuaMetric{
		{LuaPage: lua.LuaPage{Path: "data.lua", Params: "page=energy"}},
		{LuaPage: lua.LuaPage{Path: "data.lua", Params: "page=ecoStat"}},
		{LuaPage: lua.LuaPage{Path: "data.lua", Params: "page=overview"}},
	})

	fc := &FritzboxCollector{LuaSession: &lua.LuaSession{BaseURL: srv.URL, Username: "user", Password: "wrong", ApiVer: "v1"}}
	for scrape := 0; scrape < 3; scrape++ {
		fc.collectLua(make(chan prometheus.Metric), map[string]bool{})
	}

	if logins != 1 {
		t.Errorf("got %d logins, want 1", logins)
	}
}
