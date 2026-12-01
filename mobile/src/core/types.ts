// Shapes of the core's JSON API — the same as `kergui serve` (docs/api.md).
// Go structs without json tags serialise with their field names.

export type Device = {
  ID: string;
  MAC: string;
  IP: string;
  Hostname: string;
  CustomName: string;
  Vendor: string;
  SSID: string;
  FirstSeen: string;
  LastSeen: string;
  Connected: boolean;
  Blocked: boolean;
  NewlySeen: boolean;
  /**
   * The household approved it (#58): « Autoriser », or a name given. It then
   * never alerts. Set by the phone's core; absent on lists from elsewhere.
   */
  Approved?: boolean;
  /**
   * What the phone's core says the device is to the household (#69): « Self »
   * is the phone running the app (#86), « Owner » a phone of the household's
   * owner (#87). A marked device is left out of the Devices tab, its counts,
   * its alerts and the inbox. Absent otherwise.
   */
  Mark?: DeviceMark;
  /** The household's notes on it (a backup's « notes » column). */
  Notes?: string;
  /**
   * When the household last set its name or notes (#95), RFC 3339; absent
   * when never. The owner's phone and the relay each keep a copy of the
   * labels: the later edit wins.
   */
  LabelAt?: string;
};

/**
 * A device's name and notes as the household set them, and when (#95):
 * GET /api/labels, and the body of POST /api/labels on the core or, signed,
 * on the relay. A missing name or notes leaves that one as it is.
 */
export type DeviceLabel = { mac: string; name?: string; notes?: string; at: string };

/** The marks the core puts on a device (mobilecore/self.go). */
export type DeviceMark = 'Self' | 'Owner';

/**
 * A device's consumption over one month (GET /api/usage). sent is its upload,
 * received its download; months recorded before the split have only bytes.
 */
export type Usage = {
  mac: string;
  period: string;
  bytes: number;
  sent: number;
  received: number;
  /** The period's days (#149): what a relay hands the phone to merge day by day. */
  days?: UsageDay[];
  /**
   * Set when sent + received add up to less than bytes (#149): the first day
   * ("YYYY-MM-DD") from which they cover every day.
   */
  split_since?: string;
  /** Another Kergui's figures (the relay, the hub's backup) add to this phone's (#149). */
  others?: boolean;
};

/** A device's consumption over one day ("YYYY-MM-DD"). */
export type UsageDay = { day: string; bytes: number; sent: number; received: number };

/** One sampling round of the box's byte counters (POST /api/usage/sample). */
export type UsageSample = { devices: number; bytes: number; baseline: boolean };

export type RouterInfo = {
  BaseURL: string;
  Vendor: string;
  Model: string;
  Firmware: string;
  AdapterID: string;
  Confidence: number;
  Reachable: boolean;
  /**
   * The box serial number, upper case (e.g. "ZTEG1A2B3C4D"): the identity a
   * Pro pass binds to. Empty when the model does not expose it yet. Only
   * /api/inspect fills it in (it needs the box login).
   */
  SerialNumber?: string;
};

/** GET /api/inspect: discovery plus what the logged-in adapter read. */
export type InspectReport = {
  Info: RouterInfo;
  AuthOK: boolean;
  Warnings: string[] | null;
};

export type WiFiSSID = {
  id: string;
  alias: string;
  band: string;
  name: string;
  enabled: boolean;
  hidden: boolean;
  security: string;
  locked?: string;
};

export type WiFiSSIDChange = {
  enabled?: boolean;
  name?: string;
  password?: string;
  hidden?: boolean;
};

/**
 * One device the box's deny lists hold (GET /api/blocked), away ones
 * included: what the « Bloqués » screen offers to free when a list is full
 * (RFC-007 D6). last_seen is RFC 3339, "" when this phone never saw it.
 */
export type BlockedDevice = {
  mac: string;
  name: string;
  last_seen: string;
  present: boolean;
  /** A firewall rule: « Bloqué ». */
  firewall: boolean;
  /** A Wi-Fi refusal: « Accès coupé ». */
  wifi: boolean;
  by_kergui: boolean;
};

export type LoginResult = { status: string; stored: boolean; adapter: string; router_id: string };

/** One line of the core's journal (GET /api/logs, or KerguiCore.journal). */
export type LogEntry = {
  seq: number;
  time: string;
  /** The logger's own spelling: DEBUG | INFO | WARN | ERROR. */
  level: string;
  msg: string;
};

/** Where a device stands under auto-reject (Max). */
export type AutoRejectState = 'pending' | 'accepted' | 'refused';

/** GET/PUT /api/autoreject: the setting, kept in the core for the app and the watch service. */
export type AutoRejectStatus = {
  enabled: boolean;
  /** When it was turned on, RFC 3339; '' when off. */
  since: string;
  delay_minutes: number;
  devices: { mac: string; state: AutoRejectState; first_seen: string; deadline: string }[];
};

/** POST /api/autoreject/run: one round of the rule. */
export type AutoRejectRun = {
  enabled: boolean;
  /** false when the pass no longer covers it: nothing was refused. */
  entitled: boolean;
  refused: { mac: string; name: string }[];
  pending: number;
  /**
   * Who enforced this round (#36): 'relay' while the household's relay
   * does, as the hub last said; the phone then touched nothing.
   */
  enforcer?: AutoRejectEnforcer;
};

/** Who enforces auto-reject (#36): the household's relay, or this phone. */
export type AutoRejectEnforcer = 'phone' | 'relay';

/** The hub's GET router/auto-reject answer, handed to the core as is. */
export type EnforcerAnswer = {
  enforcer: AutoRejectEnforcer;
  agentId?: string;
  relayHeartbeatAt?: string;
  relayHeartbeatAgeSeconds?: number;
};

/** What the MAC filter setup step did to the box (#56). */
export type FilterSetupResult = 'enabled' | 'already' | 'permit' | 'unsupported';

/**
 * The closed Wi-Fi (RFC-007), « Réservé à la maison » in the app (#111):
 * GET /api/wifi/lock. The box is the truth for display; `intended` is the
 * household's stored wish. A core whose box cannot do it answers 501.
 */
export type WiFiLockState = 'open' | 'closed' | 'window' | 'busy';

/** One enabled Wi-Fi network, as the box reports it to the closed Wi-Fi. */
export type WiFiLockAP = { id: string; band: string; name: string; mode: string; visitors: boolean };

export type WiFiLockStatus = {
  state: WiFiLockState;
  aps: WiFiLockAP[];
  household_aps: string[];
  visitor_aps: string[];
  visitors_closed: boolean;
  /** The add window; until is '' when none runs. */
  window: { until: string; minutes_left: number; can_extend: boolean };
  /** How many devices the closed networks list on the box. */
  allowed: number;
  places: number;
  places_known: boolean;
  /**
   * Reserved by the household, found open without an add window nor a
   * Kergui action to explain it: the box's page, a phone at home (#132).
   * The card asks « Le refermer ? »; auto-reject runs meanwhile.
   */
  found_open: boolean;
  /** When the core first saw it so; '' otherwise (older cores: absent). */
  found_open_since?: string;
  intended: boolean;
  since: string;
  /** The devices « déconnectés du Wi-Fi » kept by Kergui (D5). */
  cut: string[];
  /**
   * The devices the household chose for each reserved network (#160), by
   * network id; null (older cores: absent) when it never chose.
   */
  lists?: Record<string, string[]> | null;
  /**
   * The networks the reservation covers (#167): the ones the household
   * ticked, or every one it closes when it never chose (older cores: absent).
   */
  networks?: string[];
};

/** POST /api/wifi/lock/close: the preview (write-free) or what was closed. */
export type WiFiLockPreview = {
  household_aps: string[];
  visitor_aps: string[];
  closed_aps: string[];
  /**
   * The ones of closed_aps the reservation writes (#167; older cores:
   * absent): the lists, the rules and the free places are counted on them.
   */
  networks?: string[];
  visitors_closed: boolean;
  /** The allow list that would be written. */
  devices: string[];
  /** This phone, the relays and the owner's phones: always in it. */
  always: string[];
  /** The relays whose address is known; none with a relay is « relais inconnu ». */
  relays: string[];
  /** This phone; '' when the core does not find it on the box. */
  self: string;
  self_private: boolean;
  places: number;
  places_known: boolean;
  full: { kind: string; limit: number; used: number } | null;
  closed: boolean;
  /**
   * Network by network (#160; older cores: absent). What each closed
   * network gets, whether that is the household's own choice, the devices
   * offered, the ones seen on each network and the ones checked by default,
   * the free rules of the box's shared table and how many this writes.
   */
  lists?: Record<string, string[]> | null;
  per_network?: boolean;
  candidates?: string[];
  seen?: Record<string, string[]> | null;
  suggested?: Record<string, string[]> | null;
  slots?: number;
  slots_known?: boolean;
  rules?: number;
};

/** The body of a close (and of its preview). */
export type WiFiLockCloseRequest = {
  visitor_aps?: string[];
  visitors_closed?: boolean;
  /**
   * The devices chosen for each network, by network id (#160): this phone,
   * the relays and the owner's phones are added by the core all the same.
   * Absent: the lists kept from the last reservation (« Le refermer »), or
   * every authorised device when the household never chose.
   */
  allow?: Record<string, string[]>;
  /**
   * The networks ticked (#167), by id: a network left out is never written.
   * Absent: the ones ticked last time, or every one when the household
   * never chose.
   */
  networks?: string[];
};
