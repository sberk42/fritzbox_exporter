package fritzbox_upnp

import (
	"crypto/md5"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"
)

const (
	testRealm = "F!Box SOAP-Auth"
	testNonce = "F758BE72FB999CEA"
)

var regexDigestParam = regexp.MustCompile(`(\w+)="?([^",]+)"?`)

// testAuthBox simulates a FRITZ!Box with an open IGD service and a TR-064 service protected by digest authentication
type testAuthBox struct {
	password string
	logins   int // requests with credentials
	now      time.Time
}

func md5Hex(s string) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(s)))
}

func (b *testAuthBox) authorized(r *http.Request) bool {
	header := r.Header.Get("Authorization")
	if header == "" {
		return false
	}
	b.logins++

	p := map[string]string{}
	for _, m := range regexDigestParam.FindAllStringSubmatch(header, -1) {
		p[m[1]] = m[2]
	}
	ha1 := md5Hex("user:" + testRealm + ":" + b.password)
	ha2 := md5Hex(r.Method + ":" + p["uri"])
	return p["response"] == md5Hex(ha1+":"+testNonce+":"+p["nc"]+":"+p["cnonce"]+":auth:"+ha2)
}

func newTestRoot(t *testing.T, box *testAuthBox) *Root {
	t.Helper()

	desc := func(service string, controlURL string) string {
		return fmt.Sprintf(`<root><device><serviceList><service><serviceType>%s</serviceType><controlURL>%s</controlURL>`+
			`<SCPDURL>/testSCPD.xml</SCPDURL></service></serviceList></device></root>`, service, controlURL)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/igddesc.xml", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, desc(igdService, "/open")) })
	mux.HandleFunc("/tr64desc.xml", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, desc(tr64Service, "/protected")) })
	mux.HandleFunc("/testSCPD.xml", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, testSCPD) })
	mux.HandleFunc("/open", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<ok/>") })
	mux.HandleFunc("/protected", func(w http.ResponseWriter, r *http.Request) {
		if !box.authorized(r) {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s",nonce="%s",algorithm=MD5,qop="auth"`, testRealm, testNonce))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, "<ok/>")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	root, err := LoadServices(srv.URL, "user", "secret", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	box.now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	root.auth.backoff.Now = func() time.Time { return box.now }
	return root
}

// callActions simulates a scrape, which calls an action per metric
func callActions(root *Root, service string) error {
	var err error
	for i := 0; i < 5; i++ {
		_, err = root.Services[service].Actions["GetInfo"].Call(nil)
	}
	return err
}

func TestAuthHeaderIsReused(t *testing.T) {
	box := &testAuthBox{password: "secret"}
	root := newTestRoot(t, box)

	if err := callActions(root, tr64Service); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if box.logins != 5 {
		t.Fatalf("got %d requests with credentials, want one per call", box.logins)
	}
}

func TestWrongPasswordPausesLogin(t *testing.T) {
	box := &testAuthBox{password: "other"}
	root := newTestRoot(t, box)

	if err := callActions(root, tr64Service); err == nil {
		t.Fatal("expected an error")
	}
	if box.logins != 1 {
		t.Fatalf("got %d logins, want 1", box.logins)
	}
	if err := callActions(root, igdService); err != nil {
		t.Fatalf("service without authentication affected: %v", err)
	}

	box.now = box.now.Add(time.Minute)
	if err := callActions(root, tr64Service); err == nil {
		t.Fatal("expected an error")
	}
	if box.logins != 2 {
		t.Fatalf("got %d logins after the pause, want 2", box.logins)
	}

	box.password = "secret"
	box.now = box.now.Add(2 * time.Minute)
	if err := callActions(root, tr64Service); err != nil {
		t.Fatalf("no recovery after password was fixed: %v", err)
	}
}

func TestPasswordChangedWhileRunning(t *testing.T) {
	box := &testAuthBox{password: "secret"}
	root := newTestRoot(t, box)

	if err := callActions(root, tr64Service); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	box.password = "other"
	box.logins = 0
	if err := callActions(root, tr64Service); err == nil {
		t.Fatal("expected an error")
	}
	// the header accepted before and a new one, but nothing afterwards
	if box.logins != 2 {
		t.Fatalf("got %d logins, want 2", box.logins)
	}
}
