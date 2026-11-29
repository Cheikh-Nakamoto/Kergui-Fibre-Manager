package cli

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/router/httpkit"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/agent"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/entitlement"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/infra/config"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// agentStateID is the vault id the relay's own secrets live under. It is
// not a router id, so it cannot collide with one.
const agentStateID = "hub-agent"

// EnvAgentToken carries a relay token without putting it in the command
// line, where `ps` would show it to every user on the machine.
const EnvAgentToken = "KERGUI_AGENT_TOKEN"

// EnvLicensingPublicKey is the hub's licensing public key(s), base64, the
// same value the app is built with. A relay checks the entitlement token in
// the owner's policy against it before enforcing auto-reject (#36).
const EnvLicensingPublicKey = "KERGUI_LICENSING_PUBLIC_KEY"

// cmdHub dispatches `kergui hub …`, the PC relay of RFC-005: an optional
// relay for a household that has a computer at home, and the bench the
// integration tests drive.
func (a *App) cmdHub(ctx context.Context, args []string) int {
	if len(args) == 0 {
		a.hubUsage()
		return 2
	}
	switch args[0] {
	case "enroll":
		return a.cmdHubEnroll(ctx, args[1:])
	case "status":
		return a.cmdHubStatus(ctx, args[1:])
	case "help", "-h", "--help":
		a.hubUsage()
		return 0
	default:
		fmt.Fprintf(a.Err, "unknown hub command %q\n\n", args[0])
		a.hubUsage()
		return 2
	}
}

func (a *App) hubUsage() {
	fmt.Fprint(a.Err, `kergui hub — join a household on a Kergui hub (RFC-005)

Usage:
  kergui hub enroll <invite> --hub URL [--name NAME] [--kind pc|dedicated]
  kergui hub status

The invite is the QR payload from the owner's app (kgp1.…). Enrolling
generates this relay's keys, joins the household and prints a six-digit
code: it must match the one on the owner's screen. If it does not, stop —
something between you and the owner swapped a key.

Then run the relay with:
  kergui serve --hub URL --router https://192.168.1.1 --router-pin <sha256>
`)
}

func (a *App) cmdHubEnroll(ctx context.Context, args []string) int {
	var hubURL, name, kind string
	fs := flag.NewFlagSet("hub enroll", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	fs.StringVar(&hubURL, "hub", "", "hub base URL, e.g. https://hub.kergui.app")
	fs.StringVar(&name, "name", "", "a name the owner will recognise in the app")
	fs.StringVar(&kind, "kind", "pc", "pc or dedicated")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 || hubURL == "" {
		a.hubUsage()
		return 2
	}
	invite, err := trust.ParseInvite(fs.Arg(0))
	if err != nil {
		return a.fail(fmt.Errorf("that does not look like a pairing invite: %w", err))
	}

	cfg := RuntimeConfig{DBPath: config.DefaultDBPath, MasterKey: os.Getenv(config.EnvMasterKey)}
	svc, closeFn, err := a.Build(cfg)
	if err != nil {
		return a.fail(err)
	}
	if closeFn != nil {
		defer func() { _ = closeFn() }()
	}

	state, res, err := agent.Enroll(ctx, hubURL, invite, name, kind, http.DefaultClient)
	if err != nil {
		return a.fail(err)
	}
	if err := saveAgentState(ctx, svc.Vault, state); err != nil {
		return a.fail(err)
	}
	fmt.Fprintf(a.Out, "Paired with the household %s as relay %s.\n", res.TenantID, res.AgentID)
	fmt.Fprintf(a.Out, "\n  Verification code: %s\n\n", res.Code)
	fmt.Fprintln(a.Out, "It must match the code on the owner's screen. If it differs, revoke this relay.")
	fmt.Fprintln(a.Out, "The owner now signs this relay into the household's trust bundle.")
	return 0
}

func (a *App) cmdHubStatus(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("hub status", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg := RuntimeConfig{DBPath: config.DefaultDBPath, MasterKey: os.Getenv(config.EnvMasterKey)}
	svc, closeFn, err := a.Build(cfg)
	if err != nil {
		return a.fail(err)
	}
	if closeFn != nil {
		defer func() { _ = closeFn() }()
	}
	state, err := loadAgentState(ctx, svc.Vault)
	if err != nil {
		return a.fail(err)
	}
	// The token and the private identity are never printed.
	fmt.Fprintf(a.Out, "Hub:       %s\nHousehold: %s\nRelay:     %s\n", state.HubURL, state.TenantID, state.AgentID)
	if b, err := state.Bundle.Unverified(); err == nil {
		fmt.Fprintf(a.Out, "Trust:     bundle version %d\n", b.Version)
	} else {
		fmt.Fprintln(a.Out, "Trust:     no bundle yet — the owner has not published one")
	}
	return 0
}

// vaultState stores the relay's state in the encrypted vault.
type vaultState struct {
	ctx   context.Context
	vault SecretVault
}

func (v vaultState) Load() (agent.StateData, error) {
	return loadAgentState(v.ctx, v.vault)
}

func (v vaultState) Save(s agent.StateData) error {
	return saveAgentState(v.ctx, v.vault, s)
}

func saveAgentState(ctx context.Context, vlt SecretVault, s agent.StateData) error {
	if vlt == nil {
		return fmt.Errorf("no vault: set %s", config.EnvMasterKey)
	}
	blob, err := agent.Marshal(s)
	if err != nil {
		return err
	}
	return vlt.StoreSecret(ctx, agentStateID, blob)
}

func loadAgentState(ctx context.Context, vlt SecretVault) (agent.StateData, error) {
	if vlt == nil {
		return agent.StateData{}, fmt.Errorf("no vault: set %s", config.EnvMasterKey)
	}
	blob, ok, err := vlt.LoadSecret(ctx, agentStateID)
	if err != nil {
		return agent.StateData{}, err
	}
	if !ok {
		return agent.StateData{}, agent.ErrNotEnrolled
	}
	return agent.Unmarshal(blob)
}

// startRelay runs the relay alongside the LAN server, on the same handler
// `kergui serve` already exposes.
func (a *App) startRelay(ctx context.Context, svc *Services, handler http.Handler, cfg RuntimeConfig, hubURL, token, lanIP string, yield *agent.Yield) error {
	state, err := loadAgentState(ctx, svc.Vault)
	if err != nil {
		return err
	}
	if token != "" {
		state.Token = token
	}
	if hubURL == "" {
		hubURL = state.HubURL
	}
	store := &overrideState{inner: vaultState{ctx: ctx, vault: svc.Vault}, data: state}

	routerURL := cfg.Router
	lanIP = a.relayLANIP(lanIP, routerURL, svc.Logger)
	opts := a.options(cfg)
	opts.Preempt = yield.AllowPreempt
	var rule agent.AutoRejecter
	var serial agent.BoxSerial
	var endpoints agent.Endpoints
	if svc.AutoReject != nil {
		rule = agent.NewAutoRejecter(svc.AutoReject, usecase.MACFilterInput{BaseURL: routerURL, AdapterID: cfg.Adapter, Opts: opts})
	}
	if svc.Inspect != nil {
		serial = agent.InspectSerial(svc.Inspect, usecase.InspectInput{BaseURL: routerURL, AdapterID: cfg.Adapter, Opts: opts})
		endpoints = agent.InspectEndpoints(svc.Inspect, usecase.InspectInput{BaseURL: routerURL, AdapterID: cfg.Adapter, Opts: opts})
	}
	// The hub's licensing keys the entitlement token must verify with, as
	// the app is given them. Without one the relay never enforces
	// auto-reject, and the phones keep doing it.
	licensing, err := entitlement.ParseKeySet(os.Getenv(EnvLicensingPublicKey))
	if err != nil {
		return fmt.Errorf("%s: %w", EnvLicensingPublicKey, err)
	}
	conf := agent.Config{
		HubURL:  hubURL,
		Handler: handler,
		State:   store,
		Router: func(ctx context.Context) (string, error) {
			return httpkit.ProbeFingerprint(ctx, routerURL, cfg.Timeout)
		},
		LANIP:   lanIP,
		Version: a.Version,
		Credentials: func(ctx context.Context, creds domain.Credentials) error {
			return svc.Vault.Store(ctx, usecase.RouterID(routerURL), creds)
		},
		AutoReject: rule,
		Licensing:  licensing,
		BoxSerial:  serial,
		Endpoints:  endpoints,
		// The PC's names reach the household's phones through the hub
		// (#90): the `kergui export` archive, under the core's box id.
		Backup: svc.Export,
		BoxID:  usecase.RouterID(routerURL),
		Yield:  yield,
		Log:    svc.Logger,
	}
	if a.tuneRelay != nil {
		a.tuneRelay(&conf)
	}
	ag, err := agent.New(conf)
	if err != nil {
		return err
	}
	go func() {
		if err := ag.Run(ctx); err != nil && svc.Logger != nil {
			svc.Logger.Errorf("relay stopped: %v", err)
		}
	}()
	// The relay set up on a box turns its MAC filter on in blocklist mode
	// (#56), as the app does at sign-in. Best effort: the relay runs anyway.
	if svc.Filter != nil {
		go func() {
			sctx, scancel := context.WithTimeout(ctx, time.Minute)
			defer scancel()
			in := usecase.MACFilterInput{BaseURL: routerURL, AdapterID: cfg.Adapter, Opts: opts}
			if _, err := svc.Filter.Setup(sctx, in); err != nil && svc.Logger != nil {
				svc.Logger.Warnf("relay: MAC filter setup: %v", err)
			}
		}()
	}
	// Recovery of a lost owner phone (#48) is answered on the home network
	// only, on its own listener: the hub never carries it.
	if lanIP != "" {
		rec := agent.NewRecovery(agent.RecoveryConfig{
			State: store,
			Password: func(ctx context.Context) (string, error) {
				creds, ok, err := svc.Vault.Load(ctx, usecase.RouterID(routerURL))
				if err != nil || !ok {
					return "", err
				}
				return creds.Password, nil
			},
			Log: svc.Logger,
		})
		go func() {
			if err := agent.ServeRecovery(ctx, agent.RecoveryAddr(lanIP), rec, svc.Logger); err != nil && svc.Logger != nil {
				svc.Logger.Warnf("relay: recovery listener: %v", err)
			}
		}()
	}
	if svc.Logger != nil {
		svc.Logger.Infof("relay: connected to the hub %s for household %s", hubURL, state.TenantID)
	}
	return nil
}

// relayLANIP is the relay's own address on the box's network: the
// --relay-ip flag, else the address this machine routes the box through
// (#137). The relay yields the box to the owner's phone at home only when it
// knows it (#94): without it, it cannot tell its own stale session from the
// owner's and keeps evicting, so that is said at startup rather than left
// silent.
func (a *App) relayLANIP(flag, routerURL string, log port.Logger) string {
	if ip := strings.TrimSpace(flag); ip != "" {
		return ip
	}
	if ip := a.findRoute()(routerURL); !ip.IsZero() {
		if log != nil {
			log.Infof("relay: this machine's LAN address %s (detected towards the box %s; --relay-ip overrides it)", ip, routerURL)
		}
		return ip.String()
	}
	msg := fmt.Sprintf("relay: this machine's LAN address towards the box %s was not found: "+
		"the relay cannot yield the box to the owner's phone at home and will take its session over; "+
		"pass --relay-ip", routerURL)
	if log != nil {
		log.Warnf("%s", msg)
	}
	if a.Err != nil {
		fmt.Fprintln(a.Err, msg)
	}
	return ""
}

// findRoute finds the address this machine routes a box URL through.
func (a *App) findRoute() func(baseURL string) domain.IP {
	if a.routeIP != nil {
		return a.routeIP
	}
	return httpkit.RouteIP
}

// lanSelf is port.SelfLocator for `kergui serve`: this machine's address on
// the box's network, the relay's own (relayLANIP): --relay-ip, else the
// address it routes the box through. The reserved Wi-Fi always keeps it in
// its list and never takes it off (#142), as the phone's core does for the
// phone.
type lanSelf struct {
	ip   string
	find func(baseURL string) domain.IP
}

// SelfIP implements port.SelfLocator.
func (s lanSelf) SelfIP(_ context.Context, baseURL string) domain.IP {
	if ip, err := domain.ParseIP(strings.TrimSpace(s.ip)); err == nil {
		return ip
	}
	return s.find(baseURL)
}

// overrideState lets a flag override the stored token for one run without
// writing it back.
type overrideState struct {
	inner vaultState
	data  agent.StateData
}

func (o *overrideState) Load() (agent.StateData, error) { return o.data, nil }

func (o *overrideState) Save(s agent.StateData) error {
	o.data = s
	return o.inner.Save(s)
}
