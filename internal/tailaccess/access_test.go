package tailaccess

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"github.com/tailscale/tailcat"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAuthorizationAndRateLimit(t *testing.T) {
	a := &Access{state: diskState{Devices: map[string]string{"peer-a": digest("secret"), "peer-b": digest("other")}, Confirmed: map[string]bool{"peer-a": true, "peer-b": true}}, refresh: map[string]time.Time{}}
	h := a.authorize(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	run := func(method, path, p, token string) int {
		r := httptest.NewRequest(method, path, nil)
		r = r.WithContext(context.WithValue(r.Context(), peerContextKey{}, p))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	for _, tc := range []struct {
		method, path, peer, token string
		want                      int
	}{{"GET", "/status", "peer-a", "secret", 204}, {"GET", "/status", "peer-b", "secret", 401}, {"GET", "/status", "", "secret", 401}, {"GET", "/timetable.ics", "peer-a", "secret", 404}, {"POST", "/status", "peer-a", "secret", 404}, {"POST", "/refresh", "peer-a", "secret", 204}, {"POST", "/refresh", "peer-a", "secret", 429}, {"POST", "/refresh", "peer-b", "other", 204}} {
		if got := run(tc.method, tc.path, tc.peer, tc.token); got != tc.want {
			t.Errorf("%s %s %s: got %d want %d", tc.method, tc.path, tc.peer, got, tc.want)
		}
	}
}
func TestApprovalDurableAndExpiry(t *testing.T) {
	dir := t.TempDir()
	a := &Access{dir: dir, state: diskState{Devices: map[string]string{}}, pending: map[string]*request{"id": {ID: "id", Peer: "peer", Expires: time.Now().Add(time.Minute)}}}
	if e := a.approve("id"); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(dir, "state.json")); !os.IsNotExist(e) {
		t.Fatal("approval persisted before claim")
	}
	if !a.pending["id"].Approved {
		t.Fatal("request was not approved")
	}
	if e := a.approve("id"); e == nil {
		t.Fatal("approval replay accepted")
	}
	a.pending["expired"] = &request{Expires: time.Now().Add(-time.Second)}
	if e := a.approve("expired"); e == nil {
		t.Fatal("expired approval accepted")
	}
}
func TestInvitationSingleUseAndPeerBinding(t *testing.T) {
	a := &Access{token: "invite", expires: time.Now().Add(time.Minute), pending: map[string]*request{}, output: os.Stderr}
	call := func(path, p, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), peerContextKey{}, p))
		w := httptest.NewRecorder()
		a.pair(w, r)
		return w
	}
	w := call("/request", "peer-a", `{"token":"invite"}`)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	var result map[string]string
	if e := json.Unmarshal(w.Body.Bytes(), &result); e != nil {
		t.Fatal(e)
	}
	if call("/request", "peer-b", `{"token":"invite"}`).Code != 401 {
		t.Fatal("invitation replay accepted")
	}
	b, _ := json.Marshal(map[string]string{"request_id": result["request_id"], "token": result["finish_token"]})
	if call("/finish", "peer-b", string(b)).Code != 401 {
		t.Fatal("different peer accepted")
	}
	if call("/finish", "peer-a", string(b)).Code != 409 {
		t.Fatal("unapproved claim accepted")
	}
	a.expires = time.Now().Add(-time.Second)
	if call("/finish", "peer-a", string(b)).Code != 410 {
		t.Fatal("expired claim accepted")
	}
}
func TestPrivateStatePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix mode permissions do not represent Windows ACLs")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if e := atomicFile(path, map[string]string{"x": "y"}); e != nil {
		t.Fatal(e)
	}
	st, e := os.Stat(path)
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("state permissions: %v %v", st, e)
	}
	if e = os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	var v map[string]string
	if e = readPrivate(path, &v); e == nil {
		t.Fatal("accepted public state")
	}
}

func TestStaleControlDoesNotLearnTokenOrForgeResponse(t *testing.T) {
	dir := t.TempDir()
	secret := "test-control-secret-that-must-stay-private"
	seen := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get("Authorization") + r.Header.Get("X-Tailcat-Auth")
		w.WriteHeader(204)
	}))
	defer srv.Close()
	if err := atomicFile(filepath.Join(dir, "control.json"), controlFile{Address: strings.TrimPrefix(srv.URL, "http://"), Token: secret}); err != nil {
		t.Fatal(err)
	}
	if err := Command(dir, "approve", "request", os.Stderr); err == nil {
		t.Fatal("accepted unsigned stale response")
	}
	if got := <-seen; strings.Contains(got, secret) {
		t.Fatal("control secret sent over loopback")
	}
}

func TestClaimRetryAndPrivateBearer(t *testing.T) {
	dir := t.TempDir()
	k := tailcat.NewPrivateKey()
	a := &Access{dir: dir, permanentAddress: "test-address", state: diskState{Key: k.Private, PSK: k.Public.PresharedKey, Devices: map[string]string{}}, pending: map[string]*request{"id": {ID: "id", Peer: "peer", Finish: "finish", Approved: true, Expires: time.Now().Add(time.Minute)}}, expires: time.Now().Add(time.Minute), output: io.Discard}
	call := func(peer string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/finish", strings.NewReader(`{"request_id":"id","token":"finish"}`))
		r = r.WithContext(context.WithValue(r.Context(), peerContextKey{}, peer))
		w := httptest.NewRecorder()
		a.pair(w, r)
		return w
	}
	if call("other").Code != 401 {
		t.Fatal("claim accepted from different peer")
	}
	first := call("peer")
	second := call("peer")
	if first.Code != 200 || second.Code != 200 || first.Body.String() != second.Body.String() {
		t.Fatalf("claim retry failed: %d %d", first.Code, second.Code)
	}
	var result struct {
		Bearer string `json:"bearer"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	var saved diskState
	if err := readPrivate(filepath.Join(dir, "state.json"), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Devices["peer"] != digest(result.Bearer) {
		t.Fatal("credential not durable")
	}
	mac := hmac.New(sha256.New, k.Public.PresharedKey[:])
	mac.Write([]byte("sit-ics-bearer-v1\x00peer"))
	if result.Bearer == base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatal("bearer derives from shared PSK")
	}
	a.Close()
	if call("peer").Code != 503 {
		t.Fatal("closed handler accepted claim")
	}
}

func TestAutomaticInvitationRecheck(t *testing.T) {
	a := &Access{state: diskState{Confirmed: map[string]bool{}}}
	if !a.automaticInvitationAllowedLocked() {
		t.Fatal("initial invitation blocked")
	}
	a.temp = &tailcat.Server{}
	a.expires = time.Now().Add(time.Minute)
	if a.automaticInvitationAllowedLocked() {
		t.Fatal("automatic invitation would overwrite a live manual invitation")
	}
	a.temp = nil
	a.state.Confirmed["peer"] = true
	if a.automaticInvitationAllowedLocked() {
		t.Fatal("automatic invitation allowed after permanent access")
	}
	a.state.Confirmed["peer"] = false
	a.poisoned = true
	if a.automaticInvitationAllowedLocked() {
		t.Fatal("automatic invitation allowed after state failure")
	}
}
