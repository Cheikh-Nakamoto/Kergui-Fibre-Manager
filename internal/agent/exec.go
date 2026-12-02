package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// allowed is the relay's allow-list (RFC-005, design rule 4). It is a list
// of what may run, not a list of what may not: a route added to the API
// later is unreachable from the hub until someone puts it here on purpose.
//
// /api/login and /api/discover are absent by design. Login would let a
// command change which box the relay talks to, and discover would turn the
// relay into an SSRF probe on the home LAN.
//
// op names the adapter endpoint a call uses (domain.EndpointDoc.Operation):
// one whose endpoint the box model has not had validated on hardware
// (Verified=false) is refused with 501, whatever the owner signed (#50),
// when the call is a write. A read that carries one (the Wi-Fi deny list)
// runs (#96): it cannot change the box, the app already reads it at home
// every day, and refusing it blocked the whole Wi-Fi screen through the
// relay. The app copes with a read that comes back partial.
var allowed = []route{
	{method: http.MethodGet, pattern: "/api/devices"},
	{method: http.MethodGet, pattern: "/api/wifi/ssids"},
	{method: http.MethodGet, pattern: "/api/wifi/blocked", op: "wifi_blocked"},
	{method: http.MethodGet, pattern: "/api/filter"},
	{method: http.MethodGet, pattern: "/api/usage"},
	{method: http.MethodPost, pattern: "/api/filter/toggle"},
	{method: http.MethodPost, pattern: "/api/devices/+/block", targetsDevice: true, op: "block"},
	{method: http.MethodPost, pattern: "/api/devices/+/unblock", targetsDevice: true, op: "unblock"},
	{method: http.MethodPost, pattern: "/api/devices/+/wifi-block", targetsDevice: true, op: "wifi_block"},
	{method: http.MethodPost, pattern: "/api/devices/+/wifi-unblock", targetsDevice: true, op: "wifi_unblock"},
	// SSID on / off and rename (#50); the segment is the SSID's id.
	{method: http.MethodPatch, pattern: "/api/wifi/ssids/+", kind: kindSSID, op: "wifi_ssid_set"},
	// Cut / restore Internet for the whole house (#50). These two are the
	// relay's own: it blocks every device but itself, the other relays and
	// the protected ones, one by one, through the block route.
	{method: http.MethodPost, pattern: RouteInternetCut, kind: kindCut, op: "block"},
	{method: http.MethodPost, pattern: RouteInternetRestore, kind: kindRestore, op: "unblock"},
	// The household's names and notes (#95), last write wins: the owner's
	// phone sends its own, a rename made through the relay lands here. Not
	// box work: it runs while the relay is paused for the owner at home,
	// and does not take the box back from them.
	{method: http.MethodPost, pattern: RouteLabels, kind: kindLabels},
	// The reserved Wi-Fi (RFC-007 D9, #109). The read runs on an unverified
	// box model like the Wi-Fi deny list; the writes wait for wifi_lock_write
	// to be validated on hardware (#96), the close's preview excepted.
	{method: http.MethodGet, pattern: RouteWiFiLock, op: opWiFiLock},
	{method: http.MethodPost, pattern: RouteWiFiLock + "/close", kind: kindLockClose, op: opWiFiLockWrite},
	{method: http.MethodPost, pattern: RouteWiFiLock + "/open", op: opWiFiLockWrite},
	{method: http.MethodPost, pattern: RouteWiFiLock + "/window", op: opWiFiLockWrite},
	// A co-owner away from home authorises a new phone (D10), or takes an
	// authorisation back; and WhatsApp « OK » during an add window (D9),
	// the one approval the hub's narrow key may ask for (wifilock.go). The
	// relay runs them itself, on the box side only (wifilock.go).
	{method: http.MethodPut, pattern: "/api/approvals/+", kind: kindApproval, op: opWiFiLockWrite},
	{method: http.MethodDelete, pattern: "/api/approvals/+", kind: kindApproval, op: opWiFiLockWrite},
	// A lot of reads (#152): the reads of this list, GET only, run one
	// after the other and answered in one signed result (batch.go).
	{method: http.MethodGet, pattern: trust.PathBatch, kind: kindBatch},
}

// The whole-house routes, run by the relay itself (house.go).
const (
	RouteInternetCut     = "/api/internet/cut"
	RouteInternetRestore = "/api/internet/restore"
	// RouteLabels applies the household's names and notes (#95).
	RouteLabels = "/api/labels"
)

// What a route does beyond being passed to the API.
const (
	kindPlain = iota
	kindSSID
	kindCut
	kindRestore
	kindLabels
	kindLockClose
	kindApproval
	kindBatch
)

// route is one allowed call. "+" matches exactly one path segment, and
// targetsDevice says that segment is the MAC the call acts on.
type route struct {
	method        string
	pattern       string
	targetsDevice bool
	kind          int
	op            string
}

// Refusals the relay produces on its own, before the box is touched.
var (
	ErrNotAllowed = errors.New("agent: this call is not on the relay's allow-list")
	ErrSelfHarm   = errors.New("agent: refusing to cut the relay itself")
	ErrProtected  = errors.New("agent: this device is protected")
	// ErrNotPresent refuses the hub's narrow key a device the relay cannot
	// see on the network right now.
	ErrNotPresent = errors.New("agent: this device is not on the network")
	// ErrUnverified refuses a write whose endpoint the box model has not had
	// validated on real hardware.
	ErrUnverified = errors.New("agent: this action is not yet validated on this box model")
)

// checkAllowed matches a command against the allow-list and returns the
// device it acts on, if any.
func checkAllowed(method, rawPath string) (target string, err error) {
	r, seg, err := matchRoute(method, rawPath)
	if err != nil || !r.targetsDevice {
		return "", err
	}
	return seg, nil
}

// matchRoute finds the allow-list entry for a call, and the segment "+"
// matched.
func matchRoute(method, rawPath string) (route, string, error) {
	// Normalise before matching: "/api/devices/../login" and a trailing
	// slash must not be able to reach something the list does not name.
	if strings.ContainsAny(rawPath, "?#") {
		return route{}, "", fmt.Errorf("%w: %s %s", ErrNotAllowed, method, rawPath)
	}
	clean := path.Clean("/" + strings.TrimPrefix(rawPath, "/"))
	segments := strings.Split(strings.TrimPrefix(clean, "/"), "/")

	for _, r := range allowed {
		if !strings.EqualFold(r.method, method) {
			continue
		}
		want := strings.Split(strings.TrimPrefix(r.pattern, "/"), "/")
		if len(want) != len(segments) {
			continue
		}
		match, got := true, ""
		for i, w := range want {
			switch {
			case w == "+":
				if segments[i] == "" {
					match = false
				}
				got = segments[i]
			case w != segments[i]:
				match = false
			}
			if !match {
				break
			}
		}
		if match {
			return r, got, nil
		}
	}
	return route{}, "", fmt.Errorf("%w: %s %s", ErrNotAllowed, method, clean)
}

// pollOutcome says what one turn of the long poll produced.
type pollOutcome int

const (
	// pollServed ran a command; there may be another waiting.
	pollServed pollOutcome = iota
	// pollIdle waited and found nothing: time to heartbeat again.
	pollIdle
	// pollFailed lost the hub or the lease: stand down and back off.
	pollFailed
)

// serveOne waits for one command and runs it.
func (a *Agent) serveOne(ctx context.Context) pollOutcome {
	cmd, err := a.hub.next(ctx, a.pollWait())
	switch {
	case errors.Is(err, errLeaseLost):
		a.active = false
		return pollFailed
	case err != nil:
		if ctx.Err() != nil {
			// The relay is shutting down: it still holds the lease, so Run
			// releases it on the way out and the next relay — or, for
			// auto-reject, the phone — takes over at once instead of
			// waiting the lease out.
			return pollFailed
		}
		a.log.Warnf("agent: long poll: %v", err)
		a.active = false // we no longer know whether we hold the box
		return pollFailed
	case cmd == nil:
		return pollIdle
	}

	out := a.execute(ctx, cmd)
	status := out.status
	res, err := a.signResult(cmd, out)
	if err != nil {
		a.log.Errorf("agent: signing the result: %v", err)
		return pollServed
	}
	if err := a.hub.postResult(ctx, cmd.ID, res); err != nil {
		a.log.Warnf("agent: posting the result: %v", err)
	}
	// A write changes what the household sees, so refresh the snapshot
	// rather than leave the app showing the old state for a minute.
	if status < 300 && !isRead(cmd) {
		if c, err := cmd.Envelope.Unverified(); err == nil {
			a.maybeSnapshot(ctx, c.Path)
		}
	}
	return pollServed
}

// outcome is what one command produced. asOf is set when the relay answered
// a read from what it last read of the box rather than from the box (#144).
type outcome struct {
	status int
	body   []byte
	asOf   time.Time
	// reads are a lot's answers (#152): the result then carries them.
	reads []trust.ReadResult
}

func answered(status int, body []byte) outcome { return outcome{status: status, body: body} }

// signResult signs an outcome for the hub: a read answered from the last
// read says so, with when it was read.
func (a *Agent) signResult(q *queuedCommand, out outcome) (trust.SignedResult, error) {
	if out.reads != nil {
		return trust.NewBatchResult(a.state.identity, a.state.TenantID, q.ID, q.Epoch, out.reads, a.now())
	}
	if !out.asOf.IsZero() {
		return trust.NewSnapshotResult(a.state.identity, a.state.TenantID, q.ID, q.Epoch, out.status, out.body, out.asOf, a.now())
	}
	return trust.NewResult(a.state.identity, a.state.TenantID, q.ID, q.Epoch, out.status, out.body, a.now())
}

// run is execute without where the answer came from.
func (a *Agent) run(ctx context.Context, q *queuedCommand) (int, []byte) {
	out := a.execute(ctx, q)
	return out.status, out.body
}

// execute verifies a command and, if it passes, executes it on the in-memory
// API. Every refusal is answered — signed — so the app sees why rather than
// waiting for a timeout.
func (a *Agent) execute(ctx context.Context, q *queuedCommand) outcome {
	if a.removed {
		// Removed by the household (#138): whoever signed it.
		return answered(http.StatusForbidden, refusalCode(errRelayRemoved, "relay_removed"))
	}
	cmd, err := a.verifier.VerifyCommand(q.Envelope, q.Body, a.now())
	if err != nil {
		a.log.Warnf("agent: refusing a command from the hub: %v", err)
		return answered(http.StatusForbidden, refusal(err))
	}
	rt, seg, err := matchRoute(cmd.Method, cmd.Path)
	if err != nil {
		a.log.Warnf("agent: %v", err)
		return answered(http.StatusForbidden, refusal(err))
	}
	if rt.kind == kindBatch {
		return a.batch(ctx, q, cmd)
	}
	// « Proprio prioritaire » (#94, #144, #168). Every command here came
	// through the hub's long poll (serveOne): the owner's phone at home
	// talks to the box itself, so a command the owner signed means the owner
	// is away, and it takes the box back from the session they left open,
	// a read as much as a write. Unless the owner's phone took the box again
	// right after such a command (it is at home after all, #144's ping-pong):
	// then, for DefaultHomeHold, a read is answered from the last read
	// (ownerRead), and only a write, which must apply, takes the box. Anyone else's command waits
	// while the owner is at home. The labels are the exception (#95): they
	// never reach the box, and the owner's phone at home sends its renames
	// through here too.
	switch {
	case rt.kind == kindLabels:
	case cmd.KeyID == a.verifier.OwnerKeyID() && cmd.Method == http.MethodGet:
		if !a.yield.readTakesBack() {
			return a.ownerRead(ctx, q, cmd, rt, seg)
		}
		defer a.yield.takeBack("read")()
	case cmd.KeyID == a.verifier.OwnerKeyID():
		defer a.yield.takeBack("write")()
	default:
		if paused, _ := a.yield.Paused(); paused {
			return answered(http.StatusServiceUnavailable, refusalCode(ErrOwnerAtHome, "owner_at_home"))
		}
	}
	return answered(a.onBox(ctx, q, cmd, rt, seg))
}

// ownerRead answers a read the owner signed while their phone is known to be
// at home, less than DefaultHomeHold after it showed it (#144, #168). While the relay has
// yielded the box to the owner's session it answers from its last read of
// that route, dated, and leaves the box alone, unless it has no such read or
// DefaultOwnerLook has run since it yielded: then it looks, with one login
// that evicts nobody. A box that answers means the owner's session has gone:
// the pause ends and the read is fresh. One that names the owner's session
// pauses the relay (again), and the read is answered from the last read, or
// refused owner_at_home when there is none.
func (a *Agent) ownerRead(ctx context.Context, q *queuedCommand, cmd trust.Command, rt route, seg string) outcome {
	if paused, _ := a.yield.Paused(); paused && !a.yield.lookDue() {
		if last, ok := a.reads.recall(rt.pattern); ok {
			return fromLastRead(last)
		}
	}
	mark := a.yield.mark()
	status, body := a.onBox(ctx, q, cmd, rt, seg)
	ownerOnBox := a.yield.mark() != mark
	if status < 300 {
		if !ownerOnBox {
			a.yield.carryOn()
		}
		return answered(status, body)
	}
	if paused, _ := a.yield.Paused(); paused {
		if last, ok := a.reads.recall(rt.pattern); ok {
			return fromLastRead(last)
		}
		if ownerOnBox {
			return answered(http.StatusServiceUnavailable, refusalCode(ErrOwnerAtHome, "owner_at_home"))
		}
	}
	return answered(status, body)
}

func fromLastRead(last lastRead) outcome {
	return outcome{status: http.StatusOK, body: last.body, asOf: last.at}
}

// onBox runs a verified, allowed command against the box, with its guards.
func (a *Agent) onBox(ctx context.Context, q *queuedCommand, cmd trust.Command, rt route, seg string) (int, []byte) {
	// Checking the signature is not box work; from here on,
	// the whole command, its guards' reads included, runs inside the lease.
	ctx, cancel, err := a.boxContext(ctx)
	if err != nil {
		a.log.Warnf("agent: not running command %s: %v", q.ID, err)
		return http.StatusServiceUnavailable, refusalCode(err, "lease_expired")
	}
	defer cancel()
	// The hub's narrow key asking for an authorisation is WhatsApp « OK »:
	// only for a device this relay saw arrive during the add window the
	// owner signed (RFC-007 D9).
	var win trust.WiFiWindow
	if rt.kind == kindApproval && a.verifier.IsHubBlock(cmd.KeyID) {
		if win, err = a.guardHubApproval(ctx, seg); err != nil {
			a.log.Warnf("agent: %v", err)
			return http.StatusForbidden, refusalCode(err, approvalRefusalCode(err))
		}
	}
	// The hub's narrow key asking for a reservation is WhatsApp « Le
	// refermer » (#132): only while the core finds the Wi-Fi the household
	// reserved open outside Kergui. Its body is never read, a preview
	// included: the relay reserves the Wi-Fi again itself.
	hubReserve := rt.kind == kindLockClose && a.verifier.IsHubBlock(cmd.KeyID)
	if hubReserve {
		if err := a.guardHubReserve(ctx); err != nil {
			a.log.Warnf("agent: %v", err)
			return http.StatusConflict, refusalCode(err, "not_found_open")
		}
	}
	// Fail closed for writes only (#96): an unvalidated read cannot harm the
	// box, while an unvalidated write might do something other than asked.
	if rt.op != "" && cmd.Method != http.MethodGet && (hubReserve || !isPreview(rt, q.Body)) {
		if err := a.requireVerified(ctx, rt.op); err != nil {
			a.log.Warnf("agent: %v", err)
			return http.StatusNotImplemented, refusalCode(err, "unverified")
		}
	}
	if rt.targetsDevice {
		if err := a.guardDevice(ctx, cmd, seg); err != nil {
			a.log.Warnf("agent: %v", err)
			return http.StatusForbidden, refusal(err)
		}
	}
	switch rt.kind {
	case kindSSID:
		if err := a.guardSSID(ctx, seg, q.Body); err != nil {
			a.log.Warnf("agent: %v", err)
			return http.StatusForbidden, refusal(err)
		}
	case kindCut:
		return a.cutInternet(ctx)
	case kindRestore:
		return a.restoreInternet(ctx, q.Body)
	case kindLockClose:
		if hubReserve {
			return a.reserveAgain(ctx)
		}
		if !isPreview(rt, q.Body) {
			if err := a.guardRelayKnown(ctx); err != nil {
				a.log.Warnf("agent: %v", err)
				return http.StatusConflict, refusalCode(err, "relay_unknown")
			}
		}
	case kindApproval:
		return a.approval(ctx, cmd.Method, seg, win.APs)
	}
	if cmd.Method == http.MethodGet && rt.pattern == "/api/usage" {
		// The counters move between two reads: take a sample first, so the
		// household sees this month as of now, not as of the last sample.
		if status, body := a.call(ctx, http.MethodPost, "/api/usage/sample", nil); status >= 300 && status != http.StatusNotImplemented {
			a.log.Warnf("agent: usage sample returned %d %s", status, body)
		}
	}
	status, body := a.call(ctx, cmd.Method, cmd.Path, q.Body)
	if status < 300 && cmd.Method == http.MethodPost && rt.targetsDevice && strings.HasSuffix(rt.pattern, "/block") {
		a.dropFromAllowList(ctx, seg)
	}
	return status, body
}

// guardDevice applies RFC-005's design rule 5: never cut the relay, and
// never a protected device. Reads are untouched.
func (a *Agent) guardDevice(ctx context.Context, cmd trust.Command, mac string) error {
	if cmd.Method == http.MethodGet {
		return nil
	}
	if b := a.verifier.Bundle(); b != nil && b.IsProtected(mac) {
		return fmt.Errorf("%w: %s", ErrProtected, mac)
	}
	// The hub's narrow WhatsApp key may only act on a device this relay has
	// itself seen on the network. The hub composes the alert the household
	// answered, so without this it could name an address that was never
	// there — and the relay would dutifully block it.
	if a.verifier.IsHubBlock(cmd.KeyID) {
		if err := a.requirePresent(ctx, mac); err != nil {
			return err
		}
	}
	own, err := a.ownDeviceMAC(ctx)
	if err != nil {
		a.log.Warnf("agent: cannot tell which device I am: %v", err)
		return nil // do not block the household because a read failed
	}
	if own != "" && sameMAC(own, mac) {
		return fmt.Errorf("%w: %s carries this relay", ErrSelfHarm, mac)
	}
	return nil
}

// requirePresent refuses a MAC the box does not currently list. The read is
// fresh on purpose: this runs on the rare narrow-key path, and a cached list
// is exactly what a hub holding a command back would exploit.
//
// A device list that cannot be read is a refusal here, not a shrug: the
// narrow key's whole justification is that the relay checked.
func (a *Agent) requirePresent(ctx context.Context, mac string) error {
	macs, err := a.deviceMACs(ctx)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotPresent, err)
	}
	for _, m := range macs {
		if sameMAC(m, mac) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrNotPresent, mac)
}

// deviceMACs reads the addresses the box currently reports.
func (a *Agent) deviceMACs(ctx context.Context) ([]string, error) {
	body, err := a.read(ctx, "/api/devices")
	if err != nil {
		return nil, err
	}
	var devices []struct {
		MAC domain.MAC `json:"MAC"`
	}
	if err := json.Unmarshal(body, &devices); err != nil {
		return nil, fmt.Errorf("agent: decoding devices: %w", err)
	}
	out := make([]string, 0, len(devices))
	for _, d := range devices {
		out = append(out, d.MAC.String())
	}
	a.noteSeen(out)
	return out, nil
}

// ownDeviceMAC finds this relay's own MAC by matching its LAN IP in the
// device list, and caches it: it does not change while the process runs.
func (a *Agent) ownDeviceMAC(ctx context.Context) (string, error) {
	if a.ownMAC != "" || a.cfg.LANIP == "" {
		return a.ownMAC, nil
	}
	status, body := a.call(ctx, http.MethodGet, "/api/devices", nil)
	if status != http.StatusOK {
		return "", fmt.Errorf("agent: reading devices returned %d", status)
	}
	var devices []struct {
		MAC domain.MAC `json:"MAC"`
		IP  domain.IP  `json:"IP"`
	}
	if err := json.Unmarshal(body, &devices); err != nil {
		return "", fmt.Errorf("agent: decoding devices: %w", err)
	}
	for _, d := range devices {
		if d.IP.String() == a.cfg.LANIP {
			a.ownMAC = d.MAC.String()
			a.verifier.Protect(a.ownMAC) // narrow keys are refused it too
			return a.ownMAC, nil
		}
	}
	return "", nil
}

// call runs one request against the in-memory API, exactly as
// mobilecore.Core.Request does.
//
// It is bounded by the lease: refused once the relay's lease deadline has
// passed, and cancelled when it comes (lease.go).
func (a *Agent) call(ctx context.Context, method, target string, body []byte) (int, []byte) {
	ctx, cancel, err := a.boxContext(ctx)
	if err != nil {
		return http.StatusServiceUnavailable, refusalCode(err, "lease_expired")
	}
	defer cancel()
	var rdr *bytes.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://relay.local"+target, rdr)
	if err != nil {
		return http.StatusBadRequest, refusal(err)
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := &recorder{header: http.Header{}, status: http.StatusOK}
	readAt := a.now()
	a.cfg.Handler.ServeHTTP(rec, req)
	if method == http.MethodGet && rec.status == http.StatusOK {
		a.reads.remember(target, rec.body.Bytes(), readAt)
	}
	return rec.status, rec.body.Bytes()
}

// refusal is the body of a refused command: a code the app can show,
// without any detail about the household's configuration.
func refusal(err error) []byte {
	b, _ := json.Marshal(map[string]string{"error": err.Error()})
	return b
}

// refusalCode is a refusal with a code the app maps to its own sentence.
func refusalCode(err error, code string) []byte {
	b, _ := json.Marshal(map[string]string{"error": err.Error(), "code": code})
	return b
}

func isRead(q *queuedCommand) bool {
	cmd, err := q.Envelope.Unverified()
	return err == nil && cmd.Method == http.MethodGet
}

func sameMAC(a, b string) bool {
	norm := func(s string) string {
		return strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(strings.TrimSpace(s)))
	}
	return norm(a) == norm(b)
}

// recorder is the in-memory http.ResponseWriter the API writes into.
type recorder struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
}

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status, r.wroteHeader = code, true
	}
}

func (r *recorder) Write(b []byte) (int, error) {
	r.wroteHeader = true
	return r.body.Write(b)
}
