package lua_client

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const (
	testSID         = "1234567890abcdef"
	testChallengeV1 = "abcd1234"
	testChallengeV2 = "2$10$5A1711$20$5A1722"
)

// testBox simulates login and data page of a FRITZ!Box
type testBox struct {
	password        string
	blockTime       int // reported with the challenge
	failedBlockTime int // reported after a failed login

	challenges int
	logins     int
	now        time.Time
}

func (b *testBox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/data.lua" {
		if r.FormValue("sid") != testSID {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprint(w, `{"ok":1}`)
		return
	}

	challenge := testChallengeV1
	want := fmt.Sprintf("%s-%x", challenge, utf16leMd5(challenge+"-"+b.password))
	if r.URL.Query().Get("version") == "2" {
		challenge = testChallengeV2
		want = calculatePbkdf2Response(challenge, b.password)
	}

	sid, blockTime := invalidSID, b.blockTime
	if response := r.FormValue("response"); response == "" {
		b.challenges++
	} else {
		b.logins++
		if response == want {
			sid = testSID
		} else {
			blockTime = b.failedBlockTime
		}
	}
	fmt.Fprintf(w, "<SessionInfo><SID>%s</SID><Challenge>%s</Challenge><BlockTime>%d</BlockTime></SessionInfo>", sid, challenge, blockTime)
}

func newTestSession(t *testing.T, box *testBox, apiVer string) *LuaSession {
	t.Helper()

	srv := httptest.NewServer(box)
	t.Cleanup(srv.Close)

	box.now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	session := &LuaSession{BaseURL: srv.URL, Username: "user", Password: "secret", ApiVer: apiVer}
	session.loginBackoff.Now = func() time.Time { return box.now }
	return session
}

// loadPages simulates a scrape, which loads a page per metric
func loadPages(session *LuaSession) error {
	var err error
	for i := 0; i < 5; i++ {
		_, err = session.LoadData(LuaPage{Path: "data.lua", Params: "page=test"})
	}
	return err
}

func assertRequests(t *testing.T, box *testBox, challenges int, logins int) {
	t.Helper()

	if box.challenges != challenges || box.logins != logins {
		t.Fatalf("got %d challenges and %d logins, want %d and %d", box.challenges, box.logins, challenges, logins)
	}
}

func TestLoginOnceForAllPages(t *testing.T) {
	for _, apiVer := range []string{"v1", "v2"} {
		t.Run(apiVer, func(t *testing.T) {
			box := &testBox{password: "secret"}
			session := newTestSession(t, box, apiVer)

			if err := loadPages(session); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			assertRequests(t, box, 1, 1)
		})
	}
}

func TestWrongPasswordPausesLogin(t *testing.T) {
	for _, apiVer := range []string{"v1", "v2"} {
		t.Run(apiVer, func(t *testing.T) {
			box := &testBox{password: "other", failedBlockTime: 2}
			session := newTestSession(t, box, apiVer)

			if err := loadPages(session); err == nil {
				t.Fatal("expected an error")
			}
			assertRequests(t, box, 1, 1)

			box.now = box.now.Add(time.Minute)
			if err := loadPages(session); err == nil {
				t.Fatal("expected an error")
			}
			assertRequests(t, box, 2, 2)

			// pause doubled, so no login after another minute
			box.now = box.now.Add(time.Minute)
			if err := loadPages(session); err == nil {
				t.Fatal("expected an error")
			}
			assertRequests(t, box, 2, 2)

			box.password = "secret"
			box.now = box.now.Add(time.Minute)
			if err := loadPages(session); err != nil {
				t.Fatalf("no recovery after password was fixed: %v", err)
			}
			assertRequests(t, box, 3, 3)
		})
	}
}

func TestBlockTimeAfterFailedLogin(t *testing.T) {
	box := &testBox{password: "other", failedBlockTime: 600}
	session := newTestSession(t, box, "v1")

	_ = loadPages(session)
	box.now = box.now.Add(599 * time.Second)
	_ = loadPages(session)
	assertRequests(t, box, 1, 1)

	box.now = box.now.Add(time.Second)
	_ = loadPages(session)
	assertRequests(t, box, 2, 2)
}

func TestBlockedBoxGetsNoCredentials(t *testing.T) {
	box := &testBox{password: "secret", blockTime: 30}
	session := newTestSession(t, box, "v1")

	if err := loadPages(session); err == nil {
		t.Fatal("expected an error")
	}
	assertRequests(t, box, 1, 0)

	box.blockTime = 0
	box.now = box.now.Add(30 * time.Second)
	if err := loadPages(session); err != nil {
		t.Fatalf("no recovery after block time: %v", err)
	}
	assertRequests(t, box, 2, 1)
}
