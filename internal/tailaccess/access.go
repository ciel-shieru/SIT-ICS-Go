// Package tailaccess implements private, locally approved companion access.
package tailaccess

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/boombuler/barcode/qr"
	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

const lifetime = 5 * time.Minute

type diskState struct {
	Confirmed map[string]bool      `json:"confirmed"`
	Version   int                  `json:"version"`
	Key       key.NodePrivate      `json:"key"`
	PSK       tailcat.PresharedKey `json:"psk"`
	Region    *tailcfg.DERPRegion  `json:"region"`
	Devices   map[string]string    `json:"devices"`
}
type controlFile struct {
	Address string `json:"address"`
	Token   string `json:"token"`
}
type invitation struct {
	Version int       `json:"version"`
	Address string    `json:"address"`
	Port    int       `json:"port"`
	Expires time.Time `json:"expires"`
	Token   string    `json:"token"`
}
type request struct {
	ID       string
	Peer     string
	Finish   string
	Expires  time.Time
	Approved bool
	Bearer   string
}
type Access struct {
	mu               sync.Mutex
	inviteMu         sync.Mutex
	lock             *os.File
	done             chan struct{}
	generation       uint64
	expiryCancel     chan struct{}
	dir              string
	state            diskState
	permanent        *tailcat.Server
	permanentAddress string
	temp             *tailcat.Server
	temporaryHTTP    *http.Server
	controlHTTP      *http.Server
	permanentHTTP    *http.Server
	token            string
	expires          time.Time
	pending          map[string]*request
	refresh          map[string]time.Time
	output           io.Writer
	closed           bool
	poisoned         bool
	controlToken     string
	port             int
}
type peerContextKey struct{}
type generationContextKey struct{}

func StateDir() (string, error) {
	if d := os.Getenv("TAILCAT_STATE_DIR"); d != "" {
		return d, nil
	}
	d, e := os.UserConfigDir()
	if e != nil {
		return "", e
	}
	return filepath.Join(d, "sit-ics-go", "tailcat"), nil
}
func random() (string, error) {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func same(a, b string) bool  { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
func atomicFile(path string, value any) error {
	b, e := json.Marshal(value)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(b)
	}
	if e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if e = replaceFile(name, path); e != nil {
		return e
	}
	if e = syncDir(filepath.Dir(path)); e != nil {
		return &postRenameError{e}
	}
	return nil
}

type postRenameError struct{ err error }

func (e *postRenameError) Error() string { return e.err.Error() }
func (e *postRenameError) Unwrap() error { return e.err }
func privateDir(dir string) error {
	if e := os.MkdirAll(filepath.Dir(dir), 0700); e != nil {
		return e
	}
	e := os.Mkdir(dir, 0700)
	created := e == nil
	if e != nil && !errors.Is(e, os.ErrExist) {
		return e
	}
	return protectDir(dir, created)
}
func readPrivate(path string, dst any) error {
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if e = checkPrivate(path, st); e != nil {
		return e
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, dst)
}
func (a *Access) save() error { return atomicFile(filepath.Join(a.dir, "state.json"), a.state) }

// Start initializes and persists the server before making it available.
func Start(dir string, port int, handler http.Handler, out io.Writer) (*Access, error) {
	if e := privateDir(dir); e != nil {
		return nil, e
	}
	lock, e := lockState(dir)
	if e != nil {
		return nil, e
	}
	a := &Access{dir: dir, pending: map[string]*request{}, refresh: map[string]time.Time{}, output: out, port: port, lock: lock, done: make(chan struct{})}
	success := false
	defer func() {
		if !success {
			a.Close()
		}
	}()
	if v, _ := strconv.ParseBool(os.Getenv("TS_DEBUG_ADDR")); v {
		return nil, errors.New("TS_DEBUG_ADDR must be disabled in tailcat mode")
	}
	e = readPrivate(filepath.Join(dir, "state.json"), &a.state)
	fresh := errors.Is(e, os.ErrNotExist)
	if e != nil && !fresh {
		return nil, fmt.Errorf("load tailcat state: %w", e)
	}
	if fresh {
		k := tailcat.NewPrivateKey()
		a.state = diskState{Version: 1, Key: k.Private, PSK: k.Public.PresharedKey, Devices: map[string]string{}, Confirmed: map[string]bool{}}
	} else if a.state.Version != 1 || a.state.Key.IsZero() || a.state.PSK.IsZero() || a.state.Region == nil || a.state.Devices == nil {
		return nil, errors.New("invalid tailcat state")
	}
	if a.state.Confirmed == nil {
		a.state.Confirmed = map[string]bool{}
		for p := range a.state.Devices {
			a.state.Confirmed[p] = true
		}
	}
	a.permanent = &tailcat.Server{Key: a.state.Key, PresharedKey: a.state.PSK, Region: a.state.Region, Logf: func(string, ...any) {}, AllowClient: func(k key.NodePublic) bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		_, ok := a.state.Devices[k.String()]
		return ok && !a.closed && !a.poisoned
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ln, e := a.permanent.Listen(ctx, "tcp", fmt.Sprintf(":%d", port))
	if e != nil {
		return nil, fmt.Errorf("start tailcat: %w", e)
	}
	fail := func(err error) (*Access, error) { a.Close(); return nil, err }
	if fresh {
		ci, err := tailcat.ParseAddr(a.permanent.TailcatAddr())
		if err != nil || len(ci.Region) != 1 {
			return fail(errors.New("tailcat did not select a DERP region"))
		}
		a.state.Region = ci.Region[0]
		if e = a.save(); e != nil {
			return fail(fmt.Errorf("save tailcat identity: %w", e))
		}
	}
	a.permanentAddress = string(a.permanent.TailcatAddr())
	a.permanentHTTP = &http.Server{Handler: a.authorize(handler), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192, ConnContext: peerContext(a.permanent)}
	go a.permanentHTTP.Serve(ln)
	if e = a.startControl(); e != nil {
		return fail(e)
	}
	code, err := a.newAutomaticInvitation()
	if err != nil {
		return fail(err)
	}
	if code != "" {
		a.printInvitation(code)
	}
	go a.rotate()
	success = true
	return a, nil
}
func (a *Access) confirmed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, confirmed := range a.state.Confirmed {
		if confirmed {
			return true
		}
	}
	return false
}
func peerContext(s *tailcat.Server) func(context.Context, net.Conn) context.Context {
	return func(ctx context.Context, c net.Conn) context.Context {
		if k, ok := s.PeerKey(c.RemoteAddr()); ok {
			return context.WithValue(ctx, peerContextKey{}, k.String())
		}
		return ctx
	}
}
func peer(r *http.Request) string { p, _ := r.Context().Value(peerContextKey{}).(string); return p }
func (a *Access) authorize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !((r.Method == "GET" && (r.URL.Path == "/status" || r.URL.Path == "/wakey-sitizen/timetable.json")) || (r.Method == "POST" && r.URL.Path == "/refresh")) {
			http.NotFound(w, r)
			return
		}
		p := peer(r)
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		a.mu.Lock()
		hash, ok := a.state.Devices[p]
		authorized := !a.closed && !a.poisoned && p != "" && ok && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") && same(hash, digest(token))
		if authorized {
			if a.state.Confirmed == nil {
				a.state.Confirmed = map[string]bool{}
			}
			if !a.state.Confirmed[p] {
				a.state.Confirmed[p] = true
				if err := a.save(); err != nil {
					delete(a.state.Confirmed, p)
					var renamed *postRenameError
					if errors.As(err, &renamed) {
						a.poisoned = true
					}
					authorized = false
				}
			}
		}
		if authorized && r.Method == "POST" {
			now := time.Now()
			if now.Sub(a.refresh[p]) < time.Minute {
				a.mu.Unlock()
				http.Error(w, "rate limit", http.StatusTooManyRequests)
				return
			}
			a.refresh[p] = now
		}
		a.mu.Unlock()
		if !authorized {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (a *Access) Close() {
	a.inviteMu.Lock()
	defer a.inviteMu.Unlock()
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	if a.done != nil {
		close(a.done)
	}
	if a.expiryCancel != nil {
		close(a.expiryCancel)
		a.expiryCancel = nil
	}
	temp := a.temp
	th := a.temporaryHTTP
	ch := a.controlHTTP
	ph := a.permanentHTTP
	a.mu.Unlock()
	if th != nil {
		th.Close()
	}
	if temp != nil {
		temp.Close()
	}
	if ch != nil {
		ch.Close()
	}
	if ph != nil {
		ph.Close()
	}
	if a.permanent != nil {
		a.permanent.Close()
	}
	if a.controlToken != "" {
		var current controlFile
		path := filepath.Join(a.dir, "control.json")
		if readPrivate(path, &current) == nil && same(current.Token, a.controlToken) {
			_ = os.Remove(path)
		}
	}
	unlockState(a.lock)
}
func (a *Access) rotate() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-a.done:
			return
		case <-ticker.C:
			a.mu.Lock()
			active := a.temp != nil && time.Now().Before(a.expires)
			a.mu.Unlock()
			if !active && !a.confirmed() {
				code, e := a.newAutomaticInvitation()
				if e != nil {
					fmt.Fprintln(a.output, "tailcat: could not refresh pairing invitation")
				} else if code != "" {
					a.printInvitation(code)
				}
			}
		}
	}
}
func (a *Access) printInvitation(code string) {
	img, e := qr.Encode(code, qr.L, qr.Auto)
	if e == nil {
		fmt.Fprintln(a.output, "Tailcat pairing invitation (expires in five minutes):")
		printQR(a.output, img)
	}
}
func (a *Access) newInvitation() (string, error) {
	a.inviteMu.Lock()
	defer a.inviteMu.Unlock()
	return a.newInvitationLocked(false)
}
func (a *Access) newAutomaticInvitation() (string, error) {
	a.inviteMu.Lock()
	defer a.inviteMu.Unlock()
	return a.newInvitationLocked(true)
}

// automaticInvitationAllowedLocked is evaluated both before and after listener creation.
func (a *Access) automaticInvitationAllowedLocked() bool {
	if a.closed || a.poisoned {
		return false
	}
	for _, confirmed := range a.state.Confirmed {
		if confirmed {
			return false
		}
	}
	return a.temp == nil || !time.Now().Before(a.expires)
}
func (a *Access) newInvitationLocked(automatic bool) (string, error) {
	a.mu.Lock()
	if a.closed || a.poisoned {
		a.mu.Unlock()
		return "", errors.New("closed")
	}
	if automatic && !a.automaticInvitationAllowedLocked() {
		a.mu.Unlock()
		return "", nil
	}
	region := a.state.Region
	a.mu.Unlock()
	token, e := random()
	if e != nil {
		return "", e
	}
	s := &tailcat.Server{Region: region, Logf: func(string, ...any) {}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ln, e := s.Listen(ctx, "tcp", ":0")
	if e != nil {
		return "", e
	}
	expires := time.Now().Add(lifetime)
	inv := invitation{1, string(s.TailcatAddr()), ln.Addr().(*net.TCPAddr).Port, expires, token}
	data, e := json.Marshal(inv)
	if e != nil {
		s.Close()
		return "", e
	}
	encoded := "sit-ics-pair:v1:" + string(data)
	if _, e = qr.Encode(encoded, qr.L, qr.Auto); e != nil {
		s.Close()
		return "", e
	}
	a.mu.Lock()
	if a.closed || a.poisoned {
		a.mu.Unlock()
		s.Close()
		return "", errors.New("closed")
	}
	if automatic && !a.automaticInvitationAllowedLocked() {
		a.mu.Unlock()
		s.Close()
		return "", nil
	}
	old, oldHTTP := a.temp, a.temporaryHTTP
	if a.expiryCancel != nil {
		close(a.expiryCancel)
	}
	expiryCancel := make(chan struct{})
	a.expiryCancel = expiryCancel
	a.generation++
	generation := a.generation
	a.temp = s
	a.token = token
	a.expires = expires
	a.pending = map[string]*request{}
	h := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { a.pairGeneration(w, r, generation) }), ConnContext: peerContext(s), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, MaxHeaderBytes: 4096}
	a.temporaryHTTP = h
	a.mu.Unlock()
	if oldHTTP != nil {
		oldHTTP.Close()
	}
	if old != nil {
		old.Close()
	}
	go h.Serve(ln)
	go func() {
		timer := time.NewTimer(time.Until(expires))
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-a.done:
			return
		case <-expiryCancel:
			return
		}
		a.mu.Lock()
		if a.generation == generation {
			a.expiryCancel = nil
			a.temp = nil
			a.temporaryHTTP = nil
			a.token = ""
			a.pending = map[string]*request{}
		}
		a.mu.Unlock()
		h.Close()
		s.Close()
	}()
	return encoded, nil
}
func (a *Access) pairGeneration(w http.ResponseWriter, r *http.Request, g uint64) {
	a.pair(w, r.WithContext(context.WithValue(r.Context(), generationContextKey{}, g)))
}
func (a *Access) pair(w http.ResponseWriter, r *http.Request) {
	rec := httptest.NewRecorder()
	notice := a.pairInner(rec, r)
	for k, values := range rec.Header() {
		for _, v := range values {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
	if notice != "" {
		fmt.Fprintf(a.output, "Tailcat pairing request: approve with: sit-ics approve %s\n", notice)
	}
}
func (a *Access) pairInner(w http.ResponseWriter, r *http.Request) (notice string) {
	if r.Method != "POST" || (r.URL.Path != "/request" && r.URL.Path != "/finish") {
		http.NotFound(w, r)
		return
	}
	p := peer(r)
	if p == "" {
		http.Error(w, "unauthorized", 401)
		return
	}
	var body struct {
		Token     string `json:"token"`
		RequestID string `json:"request_id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
		http.Error(w, "bad request", 400)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.poisoned {
		http.Error(w, "closed", 503)
		return ""
	}
	if g, ok := r.Context().Value(generationContextKey{}).(uint64); ok && g != a.generation {
		http.Error(w, "expired", 410)
		return
	}
	if time.Now().After(a.expires) {
		http.Error(w, "expired", 410)
		return
	}
	if r.URL.Path == "/request" {
		if a.token == "" || !same(a.token, body.Token) {
			http.Error(w, "unauthorized", 401)
			return
		}
		id, e := random()
		if e != nil {
			http.Error(w, "error", 500)
			return
		}
		finish, e := random()
		if e != nil {
			http.Error(w, "error", 500)
			return
		}
		a.token = ""
		a.pending[id] = &request{ID: id, Peer: p, Finish: finish, Expires: a.expires}
		notice = id
		json.NewEncoder(w).Encode(map[string]string{"request_id": id, "finish_token": finish})
		return
	}
	req := a.pending[body.RequestID]
	if req == nil || req.Peer != p || !same(req.Finish, body.Token) || time.Now().After(req.Expires) {
		http.Error(w, "unauthorized", 401)
		return
	}
	if !req.Approved {
		http.Error(w, "pending approval", 409)
		return
	}
	if req.Bearer == "" {
		private := a.state.Key.Raw32()
		mac := hmac.New(sha256.New, private[:])
		mac.Write([]byte("sit-ics-bearer-v1\x00" + req.Peer))
		bearer := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
		prev, exists := a.state.Devices[req.Peer]
		if exists && !same(prev, digest(bearer)) {
			http.Error(w, "existing credential cannot be recovered", 409)
			return
		}
		a.state.Devices[req.Peer] = digest(bearer)
		if e := a.save(); e != nil {
			if exists {
				a.state.Devices[req.Peer] = prev
			} else {
				delete(a.state.Devices, req.Peer)
			}
			var renamed *postRenameError
			if errors.As(e, &renamed) {
				a.poisoned = true
			}
			http.Error(w, "could not save device", 500)
			return
		}
		req.Bearer = bearer
	}
	json.NewEncoder(w).Encode(map[string]any{"address": a.permanentAddress, "port": a.port, "bearer": req.Bearer})
	return
}
func (a *Access) startControl() error {
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return e
	}
	token, e := random()
	if e != nil {
		ln.Close()
		return e
	}
	a.controlHTTP = &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 45 * time.Second, MaxHeaderBytes: 4096, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := r.Header.Get("X-Tailcat-Nonce")
		if len(nonce) < 32 {
			http.Error(w, "invalid nonce", 400)
			return
		}
		bodyIn, err := io.ReadAll(io.LimitReader(r.Body, 4097))
		if err != nil || len(bodyIn) > 4096 {
			http.Error(w, "invalid request", 400)
			return
		}
		if !same(r.Header.Get("X-Tailcat-Auth"), requestMAC(token, nonce, r.Method, r.URL.EscapedPath(), bodyIn)) {
			http.Error(w, "unauthorized", 401)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(bodyIn))
		rec := httptest.NewRecorder()
		a.controlHandler(rec, r)
		body := rec.Body.Bytes()
		mac := hmac.New(sha256.New, []byte(token))
		fmt.Fprintf(mac, "response\n%s\n%d\n", nonce, rec.Code)
		mac.Write(body)
		w.Header().Set("X-Tailcat-Signature", hex.EncodeToString(mac.Sum(nil)))
		w.WriteHeader(rec.Code)
		w.Write(body)
	})}
	if e = atomicFile(filepath.Join(a.dir, "control.json"), controlFile{ln.Addr().String(), token}); e != nil {
		ln.Close()
		return e
	}
	a.controlToken = token
	go a.controlHTTP.Serve(ln)
	return nil
}
func (a *Access) controlHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "unauthorized", 401)
		return
	}
	switch r.URL.Path {
	case "/qr":
		encoded, e := a.newInvitation()
		if e != nil {
			http.Error(w, "could not create invitation", 500)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"invitation": encoded})
	case "/approve":
		var v struct {
			ID string `json:"request_id"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&v) != nil {
			http.Error(w, "bad request", 400)
			return
		}
		if e := a.approve(v.ID); e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		w.WriteHeader(204)
	default:
		http.NotFound(w, r)
	}
}
func (a *Access) approve(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	req := a.pending[id]
	if a.closed || a.poisoned || req == nil || req.Approved || time.Now().After(req.Expires) {
		return errors.New("unknown, expired or approved request")
	}
	req.Approved = true
	return nil
}

func requestMAC(token, nonce, method, path string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(token))
	fmt.Fprintf(mac, "request\n%s\n%s\n%s\n", nonce, method, path)
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// Command invokes the authenticated local control endpoint.
func Command(dir, cmd, id string, out io.Writer) error {
	var c controlFile
	if e := readPrivate(filepath.Join(dir, "control.json"), &c); e != nil {
		return fmt.Errorf("read tailcat control: %w", e)
	}
	host, _, e := net.SplitHostPort(c.Address)
	if e != nil || host != "127.0.0.1" || c.Token == "" {
		return errors.New("invalid tailcat control file")
	}
	body, _ := json.Marshal(map[string]string{"request_id": id})
	req, e := http.NewRequest("POST", "http://"+c.Address+"/"+cmd, strings.NewReader(string(body)))
	if e != nil {
		return e
	}
	nonce, e := random()
	if e != nil {
		return e
	}
	req.Header.Set("X-Tailcat-Nonce", nonce)
	req.Header.Set("X-Tailcat-Auth", requestMAC(c.Token, nonce, req.Method, req.URL.EscapedPath(), body))
	client := http.Client{Timeout: 50 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	data, e := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if e != nil || len(data) > 65536 {
		return errors.New("invalid control response")
	}
	mac := hmac.New(sha256.New, []byte(c.Token))
	fmt.Fprintf(mac, "response\n%s\n%d\n", nonce, resp.StatusCode)
	mac.Write(data)
	if !same(resp.Header.Get("X-Tailcat-Signature"), hex.EncodeToString(mac.Sum(nil))) {
		return errors.New("unauthenticated control response")
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("tailcat control: %s", resp.Status)
	}
	if cmd == "qr" {
		var v struct {
			Invitation string `json:"invitation"`
		}
		if e = json.Unmarshal(data, &v); e != nil {
			return e
		}
		img, e := qr.Encode(v.Invitation, qr.L, qr.Auto)
		if e != nil {
			return e
		}
		fmt.Fprintln(out, "Tailcat pairing invitation (expires in five minutes):")
		printQR(out, img)
	}
	return nil
}

// printQR uses explicit background colors and a four-module quiet zone so the
// code remains scannable on terminals with either light or dark themes.
func printQR(out io.Writer, img image.Image) {
	b := img.Bounds()
	black := func(x, y int) bool {
		if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
			return false
		}
		r, _, _, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
		return r == 0
	}
	for y := -4; y < b.Dy()+4; y += 2 {
		for x := -4; x < b.Dx()+4; x++ {
			top, bottom := black(x, y), black(x, y+1)
			switch {
			case top && bottom:
				fmt.Fprint(out, "\x1b[30;47m█")
			case top:
				fmt.Fprint(out, "\x1b[30;47m▀")
			case bottom:
				fmt.Fprint(out, "\x1b[30;47m▄")
			default:
				fmt.Fprint(out, "\x1b[30;47m ")
			}
		}
		fmt.Fprint(out, "\x1b[0m\n")
	}
}
