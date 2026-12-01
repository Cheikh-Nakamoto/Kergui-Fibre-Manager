package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/snapshot"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// snapshotJob is one kind of state the relay pushes on its own, with the
// cadence RFC-005 gives it. Each kind is independent: a box that cannot serve
// one page must not keep the others from being reported.
type snapshotJob struct {
	kind  string
	every time.Duration
	// onWrite says whether a write to this path changes the kind, which is
	// then read again at once: blocking a device changes the device list,
	// not the household's SSIDs. Nil: no write changes it.
	onWrite func(path string) bool
	build   func(*Agent, context.Context) ([]byte, error)
	// last is when the last snapshot that went through was read; tried is
	// when the last attempt started, whether or not it went through.
	last, tried time.Time
}

// newSnapshotJobs lists what the relay reports and how often. The new
// device's alert comes from the observations: they come right after the
// device list, before the kinds only the app opens on (#140, #151).
func newSnapshotJobs(t Timings) []*snapshotJob {
	return []*snapshotJob{
		{kind: snapshot.KindDevices, every: t.SnapshotEvery, onWrite: anyWrite, build: buildDevices},
		{kind: snapshot.KindObservations, every: t.ObservationsEvery, onWrite: anyWrite, build: buildObservations},
		{kind: snapshot.KindSSIDs, every: t.SSIDEvery, onWrite: writesSSIDs, build: buildSSIDs},
		{kind: snapshot.KindWiFiLock, every: t.SnapshotEvery, onWrite: writesWiFiLock, build: buildWiFiLock},
		{kind: snapshot.KindWiFiBlocked, every: t.SnapshotEvery, onWrite: writesWiFiBlocked, build: buildWiFiBlocked},
		// No write changes what was consumed.
		{kind: snapshot.KindUsage, every: t.UsageEvery, build: buildUsage},
	}
}

func anyWrite(string) bool { return true }

// writesSSIDs: a network switched on or off, or renamed.
func writesSSIDs(path string) bool { return strings.HasPrefix(path, "/api/wifi/ssids/") }

// writesWiFiLock: the reserved Wi-Fi itself, an authorisation, and a device
// written to (a block takes it off the allow list, a Wi-Fi cut is kept in
// the « cut » list, RFC-007 D5).
func writesWiFiLock(path string) bool {
	return strings.HasPrefix(path, RouteWiFiLock) || strings.HasPrefix(path, "/api/approvals/") ||
		strings.HasPrefix(path, "/api/devices/") || strings.HasPrefix(path, "/api/internet/")
}

// writesWiFiBlocked: a device's Wi-Fi cut or given back, and what writes
// the box's Wi-Fi lists (the reserved Wi-Fi, an authorisation).
func writesWiFiBlocked(path string) bool {
	return strings.HasSuffix(path, "/wifi-block") || strings.HasSuffix(path, "/wifi-unblock") ||
		strings.HasPrefix(path, RouteWiFiLock) || strings.HasPrefix(path, "/api/approvals/")
}

// maybeSnapshot pushes every kind that is due, or, right after a write to
// written, the kinds that write changed. The hub stores them signed, so the
// app can open on the household's state without waking the box.
func (a *Agent) maybeSnapshot(ctx context.Context, written string) {
	if !a.active {
		return
	}
	for _, job := range a.snapshots {
		if paused, _ := a.yield.Paused(); paused {
			return // yielded to the owner on the way: the rest waits too
		}
		if written != "" {
			if job.onWrite == nil || !job.onWrite(written) {
				continue
			}
		} else if a.now().Sub(job.last) < job.every {
			continue
		}
		started := a.now()
		job.tried = started
		if err := a.pushSnapshot(ctx, job); err != nil {
			// A snapshot that cannot be read or pushed is logged and retried
			// on the next round; it never stops the relay from serving
			// commands, which is what the household notices.
			a.log.Warnf("agent: %s snapshot: %v", job.kind, err)
			continue
		}
		// Counted from the start of the read, so the cadence is the one
		// asked for and not stretched by how long the box takes to answer.
		job.last = started
		a.yield.settled()
	}
}

// minSnapshotWait floors the long poll when a snapshot is due, so a kind
// that keeps failing cannot turn the loop into a spin against the hub.
const minSnapshotWait = time.Second

// untilNextSnapshot is how long until the next snapshot kind is due, so the
// long poll comes back in time for it (#140): an observations snapshot that
// waited out a 25 s long poll on top of its cadence would make the
// household's new-device alert late. False while the relay does no box work
// (standing by, or paused for the owner at home): no snapshot is coming then.
func (a *Agent) untilNextSnapshot() (time.Duration, bool) {
	if !a.active {
		return 0, false
	}
	if paused, _ := a.yield.Paused(); paused {
		return 0, false
	}
	var next time.Time
	for _, job := range a.snapshots {
		at := job.last
		if job.tried.After(at) {
			at = job.tried // a failure is retried on the next cadence, not at once
		}
		if due := at.Add(job.every); next.IsZero() || due.Before(next) {
			next = due
		}
	}
	if next.IsZero() {
		return 0, false
	}
	return max(next.Sub(a.now()), minSnapshotWait), true
}

// pushSnapshot reads one kind of state, signs it and hands it to the hub.
func (a *Agent) pushSnapshot(ctx context.Context, job *snapshotJob) error {
	body, err := job.build(a, ctx)
	if err != nil {
		return err
	}
	signed, err := trust.NewSnapshot(a.state.identity, a.state.TenantID, job.kind, a.state.AgentID, a.epoch, body, a.now())
	if err != nil {
		return fmt.Errorf("signing: %w", err)
	}
	return a.hub.postSnapshot(ctx, signed)
}

// buildDevices keeps H1's body: the /api/devices JSON exactly as the app
// already receives it.
//
// Two additions (#109): the relay marks its own entry "Relay": true, which is
// how the owner's core learns its address for the reserved Wi-Fi, and it
// notes who is there on the way: an add window's « OK » is only for a device
// it saw arrive (wifilock.go). Every other field is kept byte for byte.
func buildDevices(a *Agent, ctx context.Context) ([]byte, error) {
	body, err := a.read(ctx, "/api/devices")
	if err != nil {
		return nil, err
	}
	var devices []map[string]json.RawMessage
	if json.Unmarshal(body, &devices) != nil {
		return body, nil
	}
	own := a.relayMAC(ctx)
	macs := make([]string, 0, len(devices))
	for _, d := range devices {
		var mac domain.MAC
		if json.Unmarshal(d["MAC"], &mac) != nil {
			continue
		}
		macs = append(macs, mac.String())
		if own != "" && sameMAC(own, mac.String()) {
			d["Relay"] = json.RawMessage("true")
		}
	}
	a.noteSeen(macs)
	if own == "" {
		return body, nil
	}
	return json.Marshal(devices)
}

// buildObservations reports everything one poll says about each station, with
// the traffic counters merged in. This is what the hub diffs and what
// domain.Recognise reasons about.
//
// An adapter with no per-station view answers 501. The relay then derives what
// it can from the device list and says so, rather than reporting nothing: a
// household on such a box still deserves its "new device" alert, even without
// leases or radio capabilities.
func buildObservations(a *Agent, ctx context.Context) ([]byte, error) {
	out := snapshot.Observations{RelayMAC: a.relayMAC(ctx)}
	body, err := a.read(ctx, "/api/observations")
	switch {
	case err == nil:
		if err := json.Unmarshal(body, &out.Hosts); err != nil {
			return nil, fmt.Errorf("decoding observations: %w", err)
		}
	case errors.Is(err, errNotImplemented):
		hosts, derr := a.observationsFromDevices(ctx)
		if derr != nil {
			return nil, derr
		}
		out.Hosts, out.Degraded = hosts, true
	default:
		return nil, err
	}
	out.Names = a.householdNames(ctx)
	return json.Marshal(out)
}

// householdNames are the names the household gave its devices, as this relay
// keeps them (#95), by MAC: the hub calls a device by its name in the alerts
// (#141). Names only: the notes are the household's own and stay here. Nil
// when this relay keeps no labels (its API answers 501), and then the hub
// keeps the names it had; an empty set means nobody named anything.
func (a *Agent) householdNames(ctx context.Context) map[string]string {
	body, err := a.read(ctx, "/api/labels")
	if err != nil {
		if !errors.Is(err, errNotImplemented) {
			a.log.Warnf("agent: the household's names: %v", err)
		}
		return nil
	}
	var list struct {
		Labels []struct {
			MAC  string  `json:"mac"`
			Name *string `json:"name"`
		} `json:"labels"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		a.log.Warnf("agent: decoding the household's names: %v", err)
		return nil
	}
	out := make(map[string]string, len(list.Labels))
	for _, l := range list.Labels {
		mac, err := domain.ParseMAC(l.MAC)
		if err != nil || l.Name == nil || strings.TrimSpace(*l.Name) == "" {
			continue
		}
		out[strings.ToLower(mac.String())] = strings.TrimSpace(*l.Name)
	}
	return out
}

// buildSSIDs reports the household's Wi-Fi networks.
func buildSSIDs(a *Agent, ctx context.Context) ([]byte, error) {
	body, err := a.read(ctx, "/api/wifi/ssids")
	if err != nil {
		return nil, err
	}
	out := snapshot.SSIDs{RelayMAC: a.relayMAC(ctx)}
	if err := json.Unmarshal(body, &out.SSIDs); err != nil {
		return nil, fmt.Errorf("decoding SSIDs: %w", err)
	}
	return json.Marshal(out)
}

// buildWiFiLock reports the reserved Wi-Fi as /api/wifi/lock answers it.
// The read is the round's own (maybeWiFiLock): it feeds the heartbeat too,
// so the box is read once a minute for both.
func buildWiFiLock(a *Agent, ctx context.Context) ([]byte, error) {
	a.lock.readAt = a.now()
	body, err := a.read(ctx, RouteWiFiLock)
	a.noteLock(body, err)
	return optional(body, err)
}

// buildWiFiBlocked reports the box's Wi-Fi deny list.
func buildWiFiBlocked(a *Agent, ctx context.Context) ([]byte, error) {
	return optional(a.read(ctx, "/api/wifi/blocked"))
}

// buildUsage reports this month's consumption with its days, sampled first
// like the household's read (exec.go): this month as of now.
func buildUsage(a *Agent, ctx context.Context) ([]byte, error) {
	if status, body := a.call(ctx, http.MethodPost, "/api/usage/sample", nil); status >= 300 && status != http.StatusNotImplemented {
		a.log.Warnf("agent: usage sample returned %d %s", status, body)
	}
	return optional(a.read(ctx, "/api/usage"))
}

// optional is the body of a kind the box may not serve: a 501 is pushed as an
// empty body, which tells the app the box cannot (snapshot.go).
func optional(body []byte, err error) ([]byte, error) {
	if errors.Is(err, errNotImplemented) {
		return nil, nil
	}
	return body, err
}

// observationsFromDevices is the degraded path: one observation per device,
// with only what a device list proves.
func (a *Agent) observationsFromDevices(ctx context.Context) ([]port.ObservationView, error) {
	body, err := a.read(ctx, "/api/devices")
	if err != nil {
		return nil, err
	}
	var devices []struct {
		MAC       domain.MAC `json:"MAC"`
		IP        domain.IP  `json:"IP"`
		Hostname  string     `json:"Hostname"`
		SSID      string     `json:"SSID"`
		Connected bool       `json:"Connected"`
	}
	if err := json.Unmarshal(body, &devices); err != nil {
		return nil, fmt.Errorf("decoding devices: %w", err)
	}
	now := a.now().UTC()
	out := make([]port.ObservationView, 0, len(devices))
	for _, d := range devices {
		out = append(out, port.ObservationView{
			MAC: d.MAC.String(), At: now, IPv4: d.IP.String(),
			Hostname: d.Hostname, SSID: d.SSID, Associated: d.Connected,
		})
	}
	return out, nil
}

// relayMAC is this relay's own MAC, when it could be worked out. It is best
// effort: a relay on a network where it cannot find itself still reports.
func (a *Agent) relayMAC(ctx context.Context) string {
	mac, err := a.ownDeviceMAC(ctx)
	if err != nil {
		a.log.Warnf("agent: cannot tell which device I am: %v", err)
		return ""
	}
	return mac
}

// errNotImplemented marks a route the box's adapter cannot serve, which the
// API answers with 501.
var errNotImplemented = errors.New("agent: the router adapter does not implement this read")

// read calls one read-only route on the in-memory API and returns its body.
// It bypasses the hub's allow-list on purpose: these are the relay's own
// reads, not something the hub may ask for.
func (a *Agent) read(ctx context.Context, path string) ([]byte, error) {
	status, body := a.call(ctx, http.MethodGet, path, nil)
	switch status {
	case http.StatusOK:
		return body, nil
	case http.StatusNotImplemented:
		return nil, fmt.Errorf("%w: %s", errNotImplemented, path)
	default:
		return nil, fmt.Errorf("agent: GET %s returned %d", path, status)
	}
}

// reportSlack is what one round of the relay's own work may add to the
// observations cadence before the snapshot reaches the hub: a heartbeat, a
// device list and an observations read on the F6600P (1.5 s and 3 s
// measured, 8.7 s at worst in the PC relay's log of 2026-11-28).
const reportSlack = 10 * time.Second

// RelayReportBudget is the longest a device that joined the box waits before
// an observations snapshot carrying it reaches the hub, with these timings
// (#140). The hub's grouping window and sweep come on top; together they
// must stay under a minute (internal/hub/app's alert-delay test).
func RelayReportBudget(t Timings) time.Duration {
	every := t.ObservationsEvery
	if every == 0 {
		every = t.SnapshotEvery
	}
	return every + reportSlack
}
