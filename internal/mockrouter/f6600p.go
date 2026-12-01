package mockrouter

// F6600P imitates the ZTE F6600P, the reference box of RFC-005. Unlike the
// F660 mock above, which follows the documented contract, this one replays a
// protocol captured on real hardware (firmware ZTEGF660006SN): the
// sha256(password+token) login, the RSA key published in the main page, the
// Check header on every write, and the menuView/menuData pair that guards each
// data page.
//
// It is stateful (MAC filter, global filter switch, Wi-Fi ACL, SSIDs) and
// enforces the two rules the relay design depends on:
//
//   - one admin session at a time (RFC-005 C2): a new login evicts the
//     previous one, whose next request gets SessionTimeout;
//   - a write is accepted only with the current view's _sessionTOKEN and a
//     Check header that decrypts to sha256hex(body).
//
// The protocol constants are spelled out here rather than imported from
// internal/adapter/router/ztef6600p: that package's own tests use this mock,
// and importing it back would be a cycle. A mock that restates the wire format
// also fails loudly when the adapter quietly changes it.
//
// SSID writes (on/off, name, hidden, WPA passphrase) follow the form the
// owner validated on a live box in 2026-11 (#34): the secrets arrive
// AES-encrypted under a random key/IV pair that travels RSA-encrypted in the
// "encode" field. A form whose secrets do not decrypt is refused, as a box
// would rather than store noise as the password.
//
// RequirePasswordChange puts it in the state of a new box (#92): the login is
// accepted, but GET / answers the captured forced-change page (with the
// mock's key and token) and every other page SessionTimeout, until a
// login_changepwd form that decrypts, carries the page token and passes the
// box's strength rule sets a new password.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/fixtures"
)

// Protocol constants, as captured on the box.
const (
	f6600pCookie    = "SID_HTTPS_"
	f6600pLoginTok  = "12345678" // the value inside fixtures.ZTEF6600PLoginToken
	statusView      = "statusMgr"
	statusTag       = "devmgr_statusmgr_lua.lua"
	clientsView     = "localNetStatus"
	clientsTag      = "wlan_client_stat_lua.lua"
	filterView      = "filterCriteria"
	macFilterTag    = "firewall_macfilterv3_lua.lua"
	filterGlobalTag = "firewall_filterglobal_lua.lua"
	dhcpView        = "lanMgrIpv4"
	dhcpTag         = "Localnet_LanMgrIpv4_DHCPHostInfo_lua.lua"
	topoView        = "mmTopology"
	topoTag         = "topo_lua.lua"
	wlanAdvView     = "wlanAdvanced"
	wlanPolicyTag   = "wlan_macfilteraclpolicy_lua.lua"
	wlanRuleTag     = "wlan_macfilterrule_lua.lua"
	wlanStatusTag   = "wlan_wlanstatus_lua.lua"
	wlanBasicView   = "wlanBasic"
	wlanSSIDTag     = "wlan_wlansssidconf_lua.lua"
)

// PageToken is the per-view token the box injects in each menuView and
// demands back on every write. A fixed value is enough: the adapter re-reads
// it before each write, so a token that moved would only test the mock. It is
// exported so a test can forge a write and watch the mock refuse it.
const PageToken = "rttY3AfvuLqPpAuBdKvfyISm"

// f6600pKey is shared by every mock in the process. Generating an RSA key per
// instance would cost more than the tests it serves, and the key is public by
// construction: the box publishes it in its main page.
var f6600pKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic("mockrouter: " + err.Error())
	}
	return k
})

type macRule struct{ instID, name, mac string }

// wifiRule is one rule of the shared Wi-Fi table. id is its _InstID when
// the mock keeps ids (KeepWiFiRuleIDs); "" means its position. admitted:
// the rule was an authorisation (its AP was in Allow with it), so a switch
// to Ban reads it the other way (f6600p_wifilock.go).
type wifiRule struct {
	mac, ap, name, id string
	admitted          bool
}

type ssidEntry struct {
	id, alias, radio, name, enable, hide, psk string
}

// F6600P is a stateful mock ZTE F6600P.
type F6600P struct {
	user string

	mu        sync.Mutex
	pass      string // guarded: SetPassword changes it
	session   string // "" when nobody is logged in; only one at a time
	logins    int
	views     map[string]bool
	lastView  string
	rules     []macRule
	nextRule  int
	filterOn  bool
	filterTgt string // Discard (blocklist) or Permit (allowlist)
	wifiRules []wifiRule
	wifiACL   map[string]string // AP -> Disabled|Ban|Allow
	// fwLimit and wifiLimit cap the two lists (0: none), and wifiWrites
	// counts the Wi-Fi access control writes (f6600p_rules.go).
	fwLimit, wifiLimit int
	wifiWrites         int
	// wifiDelay is how long each Wi-Fi access-control write takes
	// (SetWiFiWriteDelay): about 1.5 s on the real box (#160).
	wifiDelay time.Duration
	// wifiKeepIDs: rule ids stay after a delete, leaving holes, instead of
	// being renumbered (RFC-007 R6, KeepWiFiRuleIDs).
	wifiKeepIDs bool
	// wifiInert: an AP switched to Allow with an empty list, which filters
	// nothing (RFC-007 W2); wifiHazards, wifiFailIn and wifiLost serve the
	// closed-Wi-Fi tests (f6600p_wifilock.go).
	wifiInert   map[string]bool
	wifiHazards []string
	wifiFailIn  int
	wifiBreakIn int
	wifiBroken  bool
	wifiLost    map[string]bool
	// wifiTouched counts, per access point, the writes that changed it: a
	// rule added or deleted, a mode switched (WiFiTouches, #167).
	wifiTouched map[string]int
	apEnabled   map[string]bool
	ssids       []ssidEntry
	// stations are the devices present on the box. The Wi-Fi client, DHCP and
	// topology pages are rendered from this one table (see f6600p_stations.go).
	stations  []Station
	nextLease int
	// forcePwd: the box demands a new admin password (RequirePasswordChange).
	forcePwd   bool
	pwdCancels int
	// parking: a login beside a live session waits for a preempt, as on
	// the real box (f6600p_preempt.go). holder names the live session,
	// parked the logins waiting (sid -> label).
	parking  bool
	holder   string
	parked   map[string]string
	preempts int
	// requests counts every HTTP request received, pageReads the data
	// pages read (GET menuData) by tag: what a refresh costs the box (#154).
	requests  int
	pageReads map[string]int
}

// NewF6600P builds a mock accepting the given credentials (default
// admin/admin). Its MAC filter and global switch start from the captured
// fixtures, so a read before any write matches the real box.
func NewF6600P(user, pass string) *F6600P {
	if user == "" {
		user = "admin"
	}
	if pass == "" {
		pass = "admin"
	}
	s := &F6600P{
		user:      user,
		pass:      pass,
		views:     map[string]bool{},
		pageReads: map[string]int{},
		filterOn:  strings.Contains(fixtures.ZTEF6600PFilterGlobal, "<ParaName>MacFilterEnable</ParaName><ParaValue>1</ParaValue>"),
		filterTgt: "Discard",
		wifiACL:   map[string]string{"DEV.WIFI.AP1": "Disabled", "DEV.WIFI.AP2": "Disabled", "DEV.WIFI.AP5": "Disabled"},
		apEnabled: map[string]bool{"DEV.WIFI.AP1": true, "DEV.WIFI.AP2": false, "DEV.WIFI.AP5": true},
		ssids: []ssidEntry{
			{id: "DEV.WIFI.AP1", alias: "SSID1", radio: "DEV.WIFI.RD1", name: "MonWiFi-2G", enable: "1", hide: "0", psk: "mock-passphrase-1"},
			{id: "DEV.WIFI.AP5", alias: "SSID5", radio: "DEV.WIFI.RD2", name: "MonWiFi-5G", enable: "1", hide: "0", psk: "mock-passphrase-5"},
		},
	}
	// The captured rules keep the names the household gave them in the
	// box's page: kergui names its own after the MAC (RFC-007 D6).
	for _, r := range parseParaInstances(fixtures.ZTEF6600PMACFilter, "OBJ_MACFILTER_ID") {
		s.addRule(r["SrcMacAddr"])
		s.rules[len(s.rules)-1].name = r["Name"]
	}
	s.stations = seedStations()
	s.nextLease = len(s.stations)
	return s
}

func (s *F6600P) addRule(mac string) {
	s.nextRule++
	s.rules = append(s.rules, macRule{
		instID: fmt.Sprintf("DEV.FW.CHAIN1.MACF%d", s.nextRule),
		name:   mac,
		mac:    mac,
	})
}

// Blocked reports whether the MAC filter currently holds a rule for mac
// (comparison is case-insensitive, as the box mixes cases).
func (s *F6600P) Blocked(mac string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rules {
		if strings.EqualFold(r.mac, mac) {
			return true
		}
	}
	return false
}

// WiFiBlocked reports whether mac has a Wi-Fi ACL rule on at least one AP
// whose policy is Ban.
func (s *F6600P) WiFiBlocked(mac string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.wifiRules {
		if strings.EqualFold(r.mac, mac) && s.wifiACL[r.ap] == "Ban" {
			return true
		}
	}
	return false
}

// SSIDState is one Wi-Fi network as the mock holds it, password included.
type SSIDState struct {
	Name            string
	Enabled, Hidden bool
	Password        string
}

// SSID reports the network whose instance id is id (DEV.WIFI.AP1...).
func (s *F6600P) SSID(id string) (SSIDState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.ssids {
		if e.id == id {
			return SSIDState{Name: e.name, Enabled: e.enable == "1", Hidden: e.hide == "1", Password: e.psk}, true
		}
	}
	return SSIDState{}, false
}

// MACFilterEnabled reports the global MAC-filter switch.
func (s *F6600P) MACFilterEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.filterOn
}

// SetMACFilter sets the global switch and its mode (Discard or Permit) as the
// box's own web page would: tests and the demo start from a given state.
func (s *F6600P) SetMACFilter(on bool, target string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.filterOn, s.filterTgt = on, target
}

// MACFilterMode reports the global switch's mode (Discard or Permit).
func (s *F6600P) MACFilterMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.filterTgt
}

// Requests counts the HTTP requests the mock received since it started or
// since ResetCounts: logins, views, data pages and writes alike (#154).
func (s *F6600P) Requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

// PageReads counts the reads (GET menuData) of one data page by its tag, e.g.
// "wlan_client_stat_lua.lua", since the mock started or since ResetCounts.
func (s *F6600P) PageReads(tag string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pageReads[tag]
}

// PagesRead returns every data page read at least once, by tag, with its
// count, since the mock started or since ResetCounts.
func (s *F6600P) PagesRead() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.pageReads)
}

// ResetCounts sets Requests and PageReads back to zero.
func (s *F6600P) ResetCounts() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = 0
	s.pageReads = map[string]int{}
}

// Logins counts the successful logins since the mock started. The failover
// test asserts that taking over the lease costs exactly one more login.
func (s *F6600P) Logins() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

// SetPassword changes the admin password, as the household does from the
// box's own pages, and ends the open session: the old password stops
// working at once.
func (s *F6600P) SetPassword(pass string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pass = pass
	s.session = ""
	s.views = map[string]bool{}
	s.lastView = ""
}

// RequirePasswordChange puts the mock in the state of a new box signed into
// with its label password: it demands a new admin password before opening
// its interface (#92).
func (s *F6600P) RequirePasswordChange() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forcePwd = true
}

// PasswordChangeRequired reports whether the mock still demands a new password.
func (s *F6600P) PasswordChangeRequired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.forcePwd
}

// PasswordChangeCancels counts the changepwd_cancel forms received; kergui
// must never send one (the owner's decision Q13).
func (s *F6600P) PasswordChangeCancels() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pwdCancels
}

// ActiveSession returns the id of the only live admin session, or "" when
// nobody is logged in. Two relays talking to the box at once would show up
// here as a changed id.
func (s *F6600P) ActiveSession() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session
}

// Handler returns the HTTP handler implementing the captured contract.
func (s *F6600P) Handler() http.Handler {
	return http.HandlerFunc(s.serve)
}

func (s *F6600P) serve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	typ, tag := q.Get("_type"), q.Get("_tag")
	s.mu.Lock()
	s.requests++
	if typ == "menuData" && r.Method == http.MethodGet {
		s.pageReads[tag]++
	}
	s.mu.Unlock()

	switch {
	case typ == "loginData" && tag == "login_entry" && r.Method == http.MethodGet:
		// The box hands out a provisional cookie before the credentials.
		http.SetCookie(w, &http.Cookie{Name: f6600pCookie, Value: "placeholder", Path: "/"})
		_, _ = w.Write([]byte(`{"sess_token":"mock-session-token","lockingTime":0}`))

	case typ == "loginData" && tag == "login_token":
		_, _ = w.Write([]byte(fixtures.ZTEF6600PLoginToken))

	case typ == "loginData" && tag == "login_entry" && r.Method == http.MethodPost:
		s.login(w, r)

	case typ == "loginData" && tag == "login_preempt" && r.Method == http.MethodPost:
		s.preempt(w, r)

	case typ == "loginData" && tag == "login_changepwd" && r.Method == http.MethodPost:
		s.changePwd(w, r)

	case typ == "menuView":
		s.menuView(w, r, tag)

	case typ == "menuData" && r.Method == http.MethodPost:
		s.menuDataWrite(w, r, tag)

	case typ == "menuData":
		s.menuDataRead(w, r, tag)

	default:
		if s.parkedCookie(r) {
			_, _ = w.Write([]byte(s.preemptPage()))
			return
		}
		if s.authed(r) && s.PasswordChangeRequired() {
			_, _ = w.Write([]byte(forcedPage()))
			return
		}
		_, _ = w.Write([]byte(s.mainPage()))
	}
}

// login mirrors the box: the password is sha256(password + login token), and a
// successful login evicts whoever held the single admin session (C2).
func (s *F6600P) login(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	s.mu.Lock()
	want := sha256hex(s.pass + f6600pLoginTok)
	s.mu.Unlock()
	if r.PostForm.Get("Username") != s.user || r.PostForm.Get("Password") != want {
		_, _ = w.Write([]byte(`{"loginErrMsg":"auth failed"}`))
		return
	}
	sid := newSID()
	s.mu.Lock()
	if s.park(sid, clientLabel(r)) {
		s.logins++
		s.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: f6600pCookie, Value: sid, Path: "/"})
		_, _ = w.Write([]byte(`{"sess_token":"mock-session-token","login_need_refresh":true}`))
		return
	}
	s.session = sid
	s.holder = clientLabel(r)
	s.logins++
	s.views = map[string]bool{} // the evicted session's views go with it
	s.lastView = ""
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: f6600pCookie, Value: sid, Path: "/"})
	_, _ = w.Write([]byte(`{"sess_token":"mock-session-token","login_need_refresh":true}`))
}

// open reports whether the request may reach the interface: a live session,
// and no new password pending.
func (s *F6600P) open(r *http.Request) bool {
	return s.authed(r) && !s.PasswordChangeRequired()
}

// authed reports whether the request carries the live session cookie. A relay
// evicted by a newer login lands here and is told its session timed out.
func (s *F6600P) authed(r *http.Request) bool {
	c, err := r.Cookie(f6600pCookie)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session != "" && c.Value == s.session
}

func (s *F6600P) menuView(w http.ResponseWriter, r *http.Request, tag string) {
	if !s.open(r) {
		writeSessionTimeout(w)
		return
	}
	s.mu.Lock()
	s.views[tag] = true
	s.lastView = tag
	s.mu.Unlock()
	_, _ = w.Write([]byte(`<script>_sessionTmpToken = "` + hexEscape(PageToken) + `";</script>`))
}

func (s *F6600P) menuDataRead(w http.ResponseWriter, r *http.Request, tag string) {
	if !s.open(r) {
		writeSessionTimeout(w)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	// Each data page is readable only after its own view, and the two pages
	// the topology screen owns only while that view is the current one.
	switch tag {
	case statusTag:
		s.guarded(w, s.views[statusView], fixtures.ZTEF6600PStatus)
	case clientsTag:
		s.guarded(w, s.views[clientsView], renderWLANClients(s.ssids, s.stations))
	case macFilterTag:
		s.guarded(w, s.views[filterView], renderMACFilter(s.rules))
	case filterGlobalTag:
		s.guarded(w, s.views[filterView], renderFilterGlobal(s.filterOn, s.filterTgt))
	case dhcpTag:
		s.guarded(w, s.lastView == dhcpView, renderDHCPHosts(s.stations))
	case topoTag:
		s.guarded(w, s.lastView == topoView, renderTopology(s.stations))
	case wlanStatusTag:
		s.guarded(w, s.views[clientsView], renderWLANStatus(s.apEnabled, s.ssids))
	case wlanPolicyTag:
		s.guarded(w, s.views[wlanAdvView], renderWiFiPolicy(s.wifiACL))
	case wlanRuleTag:
		s.guarded(w, s.views[wlanAdvView], s.renderWiFiRules())
	case wlanSSIDTag:
		s.guarded(w, s.views[wlanBasicView], renderSSIDs(s.ssids))
	default:
		http.NotFound(w, r)
	}
}

// guarded serves page when its view has been loaded, and otherwise answers
// SessionTimeout like the box does for a data page opened out of order.
func (s *F6600P) guarded(w http.ResponseWriter, viewLoaded bool, page string) {
	if !viewLoaded {
		writeSessionTimeout(w)
		return
	}
	_, _ = w.Write([]byte(page))
}

// menuDataWrite applies a write. The box checks three things before touching
// its configuration: a live session, the current view's token, and the Check
// header; the mock refuses in the same order.
func (s *F6600P) menuDataWrite(w http.ResponseWriter, r *http.Request, tag string) {
	if !s.open(r) {
		xmlError(w, "SessionTimeout")
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		xmlError(w, "FAIL")
		return
	}
	body := string(raw)
	vals, err := url.ParseQuery(body)
	if err != nil {
		xmlError(w, "FAIL")
		return
	}
	if vals.Get("_sessionTOKEN") != PageToken {
		xmlError(w, "Cette page a expiré, actualisez et essayez à nouveau.")
		return
	}
	if !checkHeaderValid(r.Header.Get("Check"), body) {
		xmlError(w, "integrity check failed")
		return
	}

	if tag == wlanRuleTag || tag == wlanPolicyTag {
		s.mu.Lock()
		slow := s.wifiDelay
		s.mu.Unlock()
		time.Sleep(slow) // a slow box (SetWiFiWriteDelay)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch tag {
	case macFilterTag:
		s.applyMACFilter(w, vals)
	case filterGlobalTag:
		s.applyFilterGlobal(w, vals)
	case wlanRuleTag:
		s.applyWiFiRule(w, vals)
	case wlanPolicyTag:
		s.applyWiFiPolicy(w, vals)
	case wlanSSIDTag:
		s.applySSID(w, vals)
	default:
		xmlError(w, "FAIL")
	}
}

func (s *F6600P) applyMACFilter(w http.ResponseWriter, vals url.Values) {
	switch vals.Get("IF_ACTION") {
	case "Apply":
		mac := vals.Get("SrcMacAddr")
		if mac == "" {
			xmlError(w, "FAIL")
			return
		}
		for _, r := range s.rules {
			if strings.EqualFold(r.mac, mac) {
				xmlError(w, "SUCC") // the box tolerates a duplicate apply
				return
			}
		}
		if s.fwLimit > 0 && len(s.rules) >= s.fwLimit {
			xmlError(w, FullAnswer)
			return
		}
		s.addRule(mac)
		xmlError(w, "SUCC")
	case "Delete":
		for i, r := range s.rules {
			if r.instID == vals.Get("_InstID") {
				s.rules = append(s.rules[:i], s.rules[i+1:]...)
				xmlError(w, "SUCC")
				return
			}
		}
		xmlError(w, "L'opération en cours est invalide")
	default:
		xmlError(w, "FAIL")
	}
}

func (s *F6600P) applyFilterGlobal(w http.ResponseWriter, vals url.Values) {
	if vals.Get("_InstID") != "IGD" || vals.Get("MacFilterTarget") != "Discard" {
		xmlError(w, "bad filter form")
		return
	}
	s.filterOn = vals.Get("MacFilterEnable") == "1"
	s.filterTgt = "Discard"
	xmlError(w, "SUCC")
}

// applyWiFiRule mirrors the box's quirks: rule names are unique across the
// whole list, and ids are positions, renumbered after every delete (or kept,
// leaving holes, after KeepWiFiRuleIDs).
func (s *F6600P) applyWiFiRule(w http.ResponseWriter, vals url.Values) {
	s.wifiWrites++
	if s.failWiFiWrite() {
		xmlError(w, "FAIL")
		return
	}
	switch vals.Get("IF_ACTION") {
	case "Apply":
		for _, r := range s.wifiRules {
			if r.name == vals.Get("Name") {
				xmlError(w, "FAIL")
				return
			}
		}
		// One table for every access point (RFC-007 R3): the limit is global.
		if s.wifiLimit > 0 && len(s.wifiRules) >= s.wifiLimit {
			xmlError(w, FullAnswer)
			return
		}
		if s.wifiLost[strings.ToLower(vals.Get("MACAddress"))] {
			xmlError(w, "SUCC") // accepted, and kept nowhere (LoseWiFiRules)
			return
		}
		s.appendWiFiRule(wifiRule{
			mac:  vals.Get("MACAddress"),
			ap:   vals.Get("Interface"),
			name: vals.Get("Name"),
		})
		s.touch(vals.Get("Interface"))
		xmlError(w, "SUCC")
	case "Delete":
		for i := range s.wifiRules {
			if s.wifiRuleID(i) == vals.Get("_InstID") {
				s.touch(s.wifiRules[i].ap)
				s.deleteWiFiRule(i)
				xmlError(w, "SUCC")
				return
			}
		}
		xmlError(w, "L'opération en cours est invalide")
	default:
		xmlError(w, "FAIL")
	}
}

// applySSID applies one SSID's whole form, as the web UI posts it.
func (s *F6600P) applySSID(w http.ResponseWriter, vals url.Values) {
	if vals.Get("IF_ACTION") != "Apply" {
		xmlError(w, "FAIL")
		return
	}
	idx := -1
	for i, e := range s.ssids {
		if e.id == vals.Get("_InstID") {
			idx = i
		}
	}
	if idx < 0 {
		xmlError(w, "FAIL")
		return
	}
	key, iv, ok := decodeFormKey(vals.Get("encode"))
	if !ok {
		xmlError(w, "FAIL")
		return
	}
	psk, ok := decryptFormValue(vals.Get("KeyPassphrase"), key, iv)
	name := vals.Get("ESSID")
	if !ok || name == "" || len(name) > 32 || (psk != "" && (len(psk) < 8 || len(psk) > 63)) {
		xmlError(w, "FAIL")
		return
	}
	e := &s.ssids[idx]
	e.name, e.psk = name, psk
	if v := vals.Get("Enable"); v == "0" || v == "1" {
		e.enable = v
		s.apEnabled[e.id] = v == "1"
	}
	if v := vals.Get("ESSIDHideEnable"); v == "0" || v == "1" {
		e.hide = v
	}
	xmlError(w, "SUCC")
}

// decodeFormKey unwraps the "encode" field: base64(RSA_PKCS1v15(key+"+"+iv)).
func decodeFormKey(encode string) (key, iv string, ok bool) {
	raw, err := base64.StdEncoding.DecodeString(encode)
	if err != nil {
		return "", "", false
	}
	plain, err := rsa.DecryptPKCS1v15(nil, f6600pKey(), raw)
	if err != nil {
		return "", "", false
	}
	return strings.Cut(string(plain), "+")
}

// decryptFormValue undoes the web UI's encodeParaValue: AES-256-CBC with key
// sha256(key), IV the first 16 bytes of sha256(iv), zero padding, base64.
// Empty stays empty.
func decryptFormValue(src, key, iv string) (string, bool) {
	if src == "" {
		return "", true
	}
	raw, err := base64.StdEncoding.DecodeString(src)
	if err != nil || len(raw) == 0 || len(raw)%aes.BlockSize != 0 {
		return "", false
	}
	k := sha256.Sum256([]byte(key))
	v := sha256.Sum256([]byte(iv))
	block, err := aes.NewCipher(k[:])
	if err != nil {
		return "", false
	}
	cipher.NewCBCDecrypter(block, v[:aes.BlockSize]).CryptBlocks(raw, raw)
	out := strings.TrimRight(string(raw), "\x00")
	for i := 0; i < len(out); i++ {
		if out[i] < 0x20 || out[i] > 0x7e {
			return "", false
		}
	}
	return out, true
}

// applyWiFiPolicy switches the modes of the whole form at once, rules kept;
// a mode the form does not offer refuses the form.
func (s *F6600P) applyWiFiPolicy(w http.ResponseWriter, vals url.Values) {
	s.wifiWrites++
	if s.failWiFiWrite() {
		xmlError(w, "FAIL")
		return
	}
	var n int
	if _, err := fmt.Sscanf(vals.Get("_InstNum"), "%d", &n); err != nil {
		xmlError(w, "FAIL")
		return
	}
	modes := map[string]string{}
	for i := 0; i < n; i++ {
		ap := vals.Get(fmt.Sprintf("_InstID_%d", i))
		if ap == "" {
			continue
		}
		mode := vals.Get(fmt.Sprintf("ACLPolicy_%d", i))
		if !validWiFiMode(mode) {
			xmlError(w, "FAIL")
			return
		}
		modes[ap] = mode
	}
	for _, ap := range sortedKeys(modes) {
		s.setWiFiMode(ap, modes[ap])
	}
	xmlError(w, "SUCC")
}

// mainPage is the page the adapter reads right after logging in: it carries
// the RSA public key and the session token.
//
// The model is written with HTML entities, as the box does. That is not
// cosmetic: discovery matches plain substrings, "f660" is a prefix of
// "f6600p", and the F660 adapter is tried first, so a plain-text model name
// here would make the mock detect as a zte_f660.
func (s *F6600P) mainPage() string {
	der, err := x509.MarshalPKIXPublicKey(&f6600pKey().PublicKey)
	if err != nil {
		panic("mockrouter: " + err.Error())
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	js := strings.ReplaceAll(strings.TrimSpace(pemStr), "\n", `\n`)
	return `<html><head><title>ZXHN &#70;&#54;&#54;&#48;&#48;&#80;</title></head><body>` +
		`<script>var pubKey = "` + js + `";</script>` +
		`<script>_sessionTmpToken = "` + hexEscape(PageToken) + `";</script>` +
		`<input type="hidden" name="_sessionTOKEN" id="_sessionTOKEN" value="` + PageToken + `"/>` +
		`</body></html>`
}

// CheckHeader is the integrity header the web UI would send with body, so a
// test can forge a write the adapter would never send and watch the mock
// judge its content rather than its signature.
func CheckHeader(body string) string {
	enc, err := rsa.EncryptPKCS1v15(rand.Reader, &f6600pKey().PublicKey, []byte(sha256hex(body)))
	if err != nil {
		panic("mockrouter: " + err.Error())
	}
	return base64.StdEncoding.EncodeToString(enc)
}

// checkHeaderValid verifies the integrity header the web UI sends with every
// write: base64(RSA_PKCS1v15(sha256hex(body))).
func checkHeaderValid(header, body string) bool {
	enc, err := base64.StdEncoding.DecodeString(header)
	if err != nil {
		return false
	}
	plain, err := rsa.DecryptPKCS1v15(nil, f6600pKey(), enc)
	return err == nil && string(plain) == sha256hex(body)
}

func renderMACFilter(rules []macRule) string {
	var b strings.Builder
	b.WriteString(`<ajax_response_xml_root><IF_ERRORSTR>SUCC</IF_ERRORSTR><OBJ_MACFILTER_ID>`)
	for _, r := range rules {
		fmt.Fprintf(&b, `<Instance>%s%s%s%s%s%s</Instance>`,
			para("_InstID", r.instID), para("Type", "Route"), para("Protocol", "ALL"),
			para("Name", r.name), para("SrcMacAddr", r.mac), para("DstMacAddr", "00:00:00:00:00:00"))
	}
	b.WriteString(`</OBJ_MACFILTER_ID></ajax_response_xml_root>`)
	return b.String()
}

func renderFilterGlobal(on bool, target string) string {
	v := "0"
	if on {
		v = "1"
	}
	return `<ajax_response_xml_root><IF_ERRORSTR>SUCC</IF_ERRORSTR><OBJ_FWBASE_ID><Instance>` +
		para("_InstID", "IGD") + para("MacFilterEnable", v) + para("MacFilterTarget", target) +
		para("UrlFilterEnable", "0") + para("UrlFilterTarget", "0") +
		`</Instance></OBJ_FWBASE_ID></ajax_response_xml_root>`
}

// renderWLANStatus serves the Wi-Fi status page as captured
// (wlan_wlanstatus.xml): each AP with its switch, alias, broadcast name and
// radio, then each radio's band.
func renderWLANStatus(enabled map[string]bool, ssids []ssidEntry) string {
	var b strings.Builder
	b.WriteString(`<ajax_response_xml_root><IF_ERRORSTR>SUCC</IF_ERRORSTR><OBJ_WLANAP_ID>`)
	for _, ap := range sortedKeys(enabled) {
		v := "0"
		if enabled[ap] {
			v = "1"
		}
		n := strings.TrimPrefix(ap, "DEV.WIFI.AP")
		alias, name, radio := "SSID"+n, "SSID"+n, "DEV.WIFI.RD1"
		if n >= "5" {
			radio = "DEV.WIFI.RD2"
		}
		for _, e := range ssids {
			if e.id == ap {
				alias, name, radio = e.alias, e.name, e.radio
			}
		}
		b.WriteString(`<Instance>` + para("_InstID", ap) + para("Enable", v) + para("Alias", alias) +
			para("ESSID", name) + para("WLANViewName", radio) + `</Instance>`)
	}
	b.WriteString(`</OBJ_WLANAP_ID><OBJ_WLANSETTING_ID><Instance>` +
		para("_InstID", "DEV.WIFI.RD1") + para("Band", "2.4GHz") + `</Instance><Instance>` +
		para("_InstID", "DEV.WIFI.RD2") + para("Band", "5GHz") + `</Instance></OBJ_WLANSETTING_ID>`)
	b.WriteString(`</ajax_response_xml_root>`)
	return b.String()
}

func renderWiFiPolicy(acl map[string]string) string {
	var b strings.Builder
	b.WriteString(`<ajax_response_xml_root><IF_ERRORSTR>SUCC</IF_ERRORSTR><OBJ_WLANAP_ID>`)
	for _, ap := range sortedKeys(acl) {
		b.WriteString(`<Instance>` + para("_InstID", ap) + para("ACLPolicy", acl[ap]) + `</Instance>`)
	}
	b.WriteString(`</OBJ_WLANAP_ID></ajax_response_xml_root>`)
	return b.String()
}

func (s *F6600P) renderWiFiRules() string {
	var b strings.Builder
	b.WriteString(`<ajax_response_xml_root><IF_ERRORSTR>SUCC</IF_ERRORSTR><OBJ_ACLCFG_ID>`)
	for i, r := range s.wifiRules {
		b.WriteString(`<Instance>` + para("_InstID", s.wifiRuleID(i)) +
			para("Name", r.name) + para("Interface", r.ap) + para("MACAddress", r.mac) + `</Instance>`)
	}
	b.WriteString(`</OBJ_ACLCFG_ID></ajax_response_xml_root>`)
	return b.String()
}

// renderSSIDs serves the SSID page the way the box does, with the secrets
// AES-encrypted under the page token.
func renderSSIDs(ssids []ssidEntry) string {
	var b strings.Builder
	b.WriteString(`<ajax_response_xml_root><IF_ERRORSTR>SUCC</IF_ERRORSTR><OBJ_WLANAP_ID>`)
	for _, s := range ssids {
		b.WriteString(`<Instance>` + para("_InstID", s.id) + para("Enable", s.enable) +
			para("BeaconType", "11iandWPA3") + para("WEPAuthMode", "None") + para("Alias", s.alias) +
			para("ESSIDHideEnable", s.hide) + para("ESSID", s.name) + para("WEPKeyIndex", "1") +
			para("WPA3EncryptType", "AESEncryption") + para("WPA3AuthMode", "SAEAuthentication") +
			para("WPAAuthMode", "PSKAuthentication") + para("WLANViewName", s.radio) +
			para("11iEncryptType", "AESEncryption") + para("WPAEncryptType", "AESEncryption") +
			para("11iAuthMode", "PSKAuthentication") + `</Instance>`)
	}
	b.WriteString(`</OBJ_WLANAP_ID><OBJ_WLANSETTING_ID><Instance>` +
		para("_InstID", "DEV.WIFI.RD1") + para("Band", "2.4GHz") + `</Instance><Instance>` +
		para("_InstID", "DEV.WIFI.RD2") + para("Band", "5GHz") + `</Instance></OBJ_WLANSETTING_ID>`)
	b.WriteString(`<OBJ_WLANPSK_ID>`)
	for _, s := range ssids {
		b.WriteString(`<Instance>` + para("_InstID", s.id+".PSK1") +
			para("KeyPassphrase", encryptParaValue(s.psk, PageToken)) + `</Instance>`)
	}
	b.WriteString(`</OBJ_WLANPSK_ID><OBJ_MAP_MASTER_ID><Instance>` +
		para("_InstID", "IGD") + para("EnBandSteer", "0") + `</Instance></OBJ_MAP_MASTER_ID>` +
		`<encode>WEPKey</encode><encode>KeyPassphrase</encode></ajax_response_xml_root>`)
	return b.String()
}

// encryptParaValue encrypts a secret the way the box does: AES-256-CBC, key
// sha256(token), IV the first 16 bytes of sha256(reversed token), zero
// padding, base64.
func encryptParaValue(plain, token string) string {
	return encryptWith(plain, token, reverseString(token))
}

// encryptWith is the web UI's encodeParaValue: AES-256-CBC, key sha256(key),
// IV the first 16 bytes of sha256(iv), zero padding, base64.
func encryptWith(plain, keyStr, ivStr string) string {
	key := sha256.Sum256([]byte(keyStr))
	ivSum := sha256.Sum256([]byte(ivStr))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		panic("mockrouter: " + err.Error())
	}
	padded := []byte(plain)
	if r := len(padded) % aes.BlockSize; r != 0 {
		padded = append(padded, make([]byte, aes.BlockSize-r)...)
	}
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, ivSum[:aes.BlockSize]).CryptBlocks(out, padded)
	return base64.StdEncoding.EncodeToString(out)
}

func reverseString(s string) string {
	b := []byte(s)
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

// sortedKeys keeps the rendered pages stable, so a test can compare them.
func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

func para(name, value string) string {
	return `<ParaName>` + name + `</ParaName><ParaValue>` + value + `</ParaValue>`
}

func writeSessionTimeout(w http.ResponseWriter) {
	_, _ = w.Write([]byte(`<?xml version="1.0"?><ajax_response_xml_root><IF_ERRORSTR>SessionTimeout</IF_ERRORSTR></ajax_response_xml_root>`))
}

func xmlError(w http.ResponseWriter, msg string) {
	_, _ = w.Write([]byte(`<ajax_response_xml_root><IF_ERRORSTR>` + msg + `</IF_ERRORSTR></ajax_response_xml_root>`))
}

func sha256hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// hexEscape writes a string the way the box's JS does, byte by byte as \xNN.
func hexEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		fmt.Fprintf(&b, `\x%02x`, s[i])
	}
	return b.String()
}
