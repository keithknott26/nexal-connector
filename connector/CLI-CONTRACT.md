# neXal connector CLI contract v1 + enrollment v2

The executable is `nexal`. Every subcommand accepts `--config /absolute/path/config.json`.
Default config is `~/Library/Application Support/Nexal/config.json` on macOS and
`~/.config/nexal/config.json` elsewhere. Output is JSON, including errors on stderr.
No credential is printed. Successful commands exit 0; failures exit nonzero.

Version 2 network enrollment is additive while legacy host enrollment migrates:

- `nexal pair-v2 --create` creates a short-lived phone enrollment. It emits a
  QR module matrix containing an HTTPS Universal Link on `link.nexal.systems`
  and an independently generated `XXXX-XXXX` manual code. The URL credential
  is in the fragment so it is not sent to the web origin or CDN logs.
- `nexal pair-v2 --status UUID` reports `waiting`, `claimed`, `authorizing`,
  `provisioning`, `joining`, `paired`, `cancelled`, `expired`, or `failed`.
- `nexal pair-v2 --cancel UUID` invalidates an uncompleted enrollment.

The polling token and completed network credential are Keychain-only. Completed
non-secret account, network and device identifiers are saved in `config.json`.
The connector never installs or pretends to supervise a privileged network
daemon; its `mesh` status remains `unavailable` until an explicitly installed
provider supplies runtime evidence.

- `nexal init --coordinator https://coordinator.example --name "My Mac"`
  Creates private-by-default, paused config and random local admin credential.
  macOS uses the login Keychain through `/usr/bin/security`; no token appears in argv.
  `--memory-limit-mib 256 --reserve-memory-mib 1024` are optional.
- `nexal enroll --code-stdin` reads the one-use enrollment code from stdin.
- `nexal coordinator-check` checks `/api/health` using the same bounded direct
  HTTPS transport as enrollment, without reading Keychain or sending credentials.
  It does not change configuration or enrollment. Success is connectivity only,
  not proof of a valid host identity or authorization. Errors distinguish DNS,
  certificate validation, timeout, connection refusal/closure, and other network
  failures using fixed messages without raw URLs, certificates or response text.
  Ambient proxy settings remain disabled and TLS verification remains required.
- `nexal run` starts a loopback-only authenticated API at `127.0.0.1:8788`,
  host heartbeat and optional pinned strict tunnel supervision. It does not install
  software, ask for root, or enable public work. While running it writes one JSON
  log record per line to stderr (attempt lifecycle, abandonment reasons, heartbeat
  failures; `INFO` and above, `DEBUG` for a development configuration). Records
  contain no credential, ciphertext, key material or coordinator URL. Stdout stays
  reserved for command output, so a supervisor must drain stderr but need not parse
  it; the record set is diagnostic and not part of the compatibility surface.
- `nexal status` queries the running local API using the admin credential. Its
  `contribution` block is the HARDENING-PLAN §36.4 / §26 answer to "why is my Mac
  or is it not contributing": one entry per condition (power, thermal, owner
  activity, free disk) with the observed value, whether that condition is
  withholding, and a plain-language reason — including when the condition is
  unknown. See the local API section for the field list and the honesty caveats.
- `nexal doctor` emits a versioned, read-only JSON setup report without requiring
  the agent to be running. It reads only the nonsecret configuration file and
  omits host names/IDs, endpoints, paths and raw errors. It never reads Keychain,
  admin/host credentials or tunnel token files, changes settings, installs
  software, starts workloads or makes network requests.
  `nexal doctor --probe` explicitly opts into the three bounded local macOS
  telemetry commands and reports point-in-time memory/idle checks, not execution
  authorization. Default output marks telemetry, connectivity and credentials
  as not checked. A missing/invalid configuration produces a blocked check in
  the report, not a raw filesystem error. Exit 0 means a report was produced,
  NOT that all checks passed; inspect `checks[].status`. Invalid flags or an
  output failure exit nonzero. `productionReady` is always false in this release.
  `nexal doctor --stun` is the ONE flag that makes `doctor` touch the network. It
  sends RFC 5389 STUN binding requests to two public servers
  (`stun.cloudflare.com:3478` and `turn.cloudflare.com:3478` by default, both free)
  and adds a `nat` block plus the `nat_reflexive` and `nat_mapping` checks:
  `{reachable,reflexiveAddress,mapping,summary,servers[]}` where `mapping` is
  `endpoint-independent`, `endpoint-dependent` or `unknown`. It sends no
  credential, no host identity and no configuration value, and it sets
  `networkContacted:true` so the report never claims an offline run it did not
  have. Without the flag, `nat_reflexive` reports `not_checked` and no packet is
  sent.
  READ THE SCOPE HONESTLY: this is OBSERVABILITY ONLY. A reflexive address is not
  reachability. There is no hole punching, no candidate signalling and no relay in
  this connector, so `doctor --stun` answers "would peer-to-peer over the internet
  even be feasible from this network", not "it works". `unknown` is a real answer
  and is what fewer than two answering servers yields; one sample is never a
  classification. See `TRANSPORT-NAT-DESIGN.md`.
  `doctor` also reports a `static_peers` check with the COUNT of configured static
  peers — never their addresses, labels or fingerprints, which are configuration
  values — and restates that a configured peer is authorized only while the
  coordinator lists its fingerprint.
- `nexal pause` persists paused state and cancels active work; requires the running API.
- `nexal resume` persists resumed state; requires the running API.
- `nexal cancel` cancels active work and fences any pull already in flight, so a
  job obtained before the cancel cannot start; requires the running API. It does
  not pause the host: new work is admitted again only after fresh telemetry.
- `nexal share-while-active on|off` persists the owner's standing choice to take
  work even while they are using this Mac; requires the running API. Only the
  "owner is active" gate is lifted — memory, disk, battery and thermal limits
  still apply, and a paused host stays paused. It is on by default: a config
  written before the setting existed loads as on, and the value is always saved
  explicitly so `off` sticks. Turning it off cancels work admitted under it;
  either change is reported to the coordinator at once rather than at the next
  heartbeat. Prints the running agent's status snapshot, like `pause`/`resume`.
- `nexal accept-jobs` asks the running development connector to accept explicitly
  private, zero-cost jobs for ten minutes even while the owner is active.
  It enables development pull in that process without starting another daemon.
  The existing memory and lease checks remain; no telemetry is fabricated.
  Repeated clicks do not extend an active grant. Pause/cancel, policy change
  or restart clears it. Production rejects the command.
  Requires matching preview v2 coordinator and migration 0005.
- `nexal policy` reads the running agent's effective resource limits.
- `nexal peers-view` reads the running agent's live view of the other Macs
  (`GET /v1/peers`); requires the running API. It is named apart from
  `nexal peers`, which manages invitations and enrollment. Each row's
  `reachability` is `same-network` (an advertised address is dialable from this
  host, so `address`/`port` are set), `no-route` (known and authorized, but
  nothing it advertised is reachable from here; `address` is empty on purpose) or
  `unknown` (nothing advertised yet). No row ever carries the coordinator's
  observed WAN address, which is the peer's NAT router, not the peer.
  `remoteAccessAvailable` is always false in this build: no private route between
  Macs on different networks exists.
- `nexal set-policy --memory-limit-mib 128 --reserve-memory-mib 512 --idle-seconds 600`
  requires all three settings explicitly.
  `--min-free-disk-mib N` sets the §36.4 disk reserve (1024–1048576 MiB). It is
  OPTIONAL and 0 keeps the reviewed 10 GiB default — 0 is never "no floor".
  It is the only one of the three new conditions that is owner-tunable: free-space
  needs differ per machine, whereas "do not run on battery" and "do not run while
  thermally throttled" are §36.4 safety properties, not preferences, so no flag
  disables them.
  `--upload-mode auto|manual|unlimited` (default `auto`) and
  `--upload-limit-kib-per-second N` add the upload-throttle dimension. These two
  are OPTIONAL so an existing three-flag caller keeps working and inherits `auto`;
  silence is read as the shaped default, never as unlimited. `--upload-mode manual`
  requires a limit of 32–1048576 KiB/s; `auto` and `unlimited` require the limit to
  be absent or 0 rather than storing a number no mode consults. No bulk upload path
  exists yet (see below), so setting these changes policy, not live traffic. It persists limits atomically, cancels
  active work and waits for fresh telemetry and coordinator contact before new
  admission. It never resumes a paused host or enables production dispatch.
  Workload memory is bounded to 64–8192 MiB, owner reserve to 128–1048576 MiB,
  and idle time to 30–86400 seconds. These are admission controls for approved
  work, not an OS-enforced sandbox for arbitrary programs.
- `nexal static-peers list|add|remove` manages owner-configured peer endpoints for
  peers mDNS cannot find — principally two Macs on different VLANs.
  `nexal static-peers add --endpoint https://10.20.0.5:8443 --fingerprint <64-hex>
  [--label "studio vlan 20"]`, `nexal static-peers remove --fingerprint <64-hex>`,
  `nexal static-peers list`. Output is the stored list plus `count`.
  WHY IT EXISTS, precisely: the peer transport ALREADY permits a routed private
  address (an RFC1918 address on another subnet satisfies the same private-IP rule
  as one on this subnet), and what does not cross a VLAN is mDNS, which is
  link-local multicast. So this supplies an address; it relaxes no security rule.
  `--endpoint` must be `https` with a LITERAL private, loopback or link-local IP
  and an explicit port — the same rule `internal/pool` enforces on every dial. A
  public address is refused. A hostname is refused, because the peer transport sets
  `Proxy:nil` and performs no DNS lookup, so a name would be a setting that
  silently never works.
  `--fingerprint` is REQUIRED and is the peer's `pool.DeviceID` (64 lowercase hex).
  CONFIGURATION IS NOT AUTHORIZATION (HARDENING-PLAN §30.2): a static entry
  contributes a dial address and the fingerprint to pin, and the coordinator's
  authorized set alone decides which fingerprints may be dialed. A configured peer
  the coordinator has not authorized is displayed as "configured, not authorized"
  and is never dialed with credentials. Adding a peer here cannot widen the
  mutual-TLS allowlist.
  Entries are sorted by fingerprint, capped at 32, and duplicate fingerprints or
  endpoints are refused rather than silently replaced. `remove` takes
  `--fingerprint`, never `--endpoint`, because the fingerprint is the stable
  identity. The command edits the configuration FILE under the same exclusive lock
  `enroll` uses; it does NOT go through the running agent's local API, and its
  output says `appliesAt: next nexal run` rather than pretending a live host picked
  up the change. A config written before this feature existed still loads: the
  `staticPeers` array is optional and absent means none.
  Cross-VLAN operations also require an inter-VLAN routing rule and a firewall that
  permits the peer port between the subnets — a silent deny there looks exactly
  like a discovery failure. Alternative to static peers: enable mDNS
  reflection/repeating on the switch (UniFi, Cisco). See `TRANSPORT-NAT-DESIGN.md`.
- `nexal identity [--fingerprint-only]` prints this host's peer fingerprint (the
  64-hex value the OTHER machine passes to `static-peers add --fingerprint`),
  generating the peer key on first run. Output is
  `{"deviceFingerprint","created","peerPort","privateKey","nextStep","authorization"}`;
  `created` is true only when a new key was minted, i.e. the value must be carried
  to the other machine. `--fingerprint-only` prints just the fingerprint as a JSON
  string. The private key is never printed; `privateKey` is a fixed sentence saying
  where it lives. The command takes the configuration lock before reading and
  records the fingerprint as `discovery.deviceFingerprint` only when none is
  recorded yet. A recorded fingerprint is the witness that an identity exists: if
  the stored key is missing or disagrees with it, the command fails rather than
  minting a new key, so an unavailable secrets store can never silently rotate the
  identity peers have pinned. Rotation is not exposed; recovering from a genuinely
  lost key means clearing the recorded fingerprint first. A fingerprint identifies
  a device; it does not authorize it.
- `nexal pair --role receiver|donor` mints a short-lived phone pairing, renders it
  as a QR code, and then polls the coordinator until it is scanned, cancelled or
  expired, printing each status transition. `--cancel <pairingId>` cancels one;
  `--status <pairingId>` reports one status and exits; `--no-poll` mints and
  renders without waiting (this is what the menu-bar app uses, so that every
  process stays inside its bounded execution); `--ascii` renders with ASCII
  characters for terminals that cannot draw Unicode half blocks; `--invert` swaps
  ink and paper for a dark terminal, where an uninverted code is a photographic
  negative most scanners refuse.
  AUTHENTICATION is the existing ENROLLED HOST credential — not the owner token
  and not a phone session — because the coordinator's pairing routes are behind
  `requireHost` and compare the device id in the path against the host's own id.
  An unenrolled Mac therefore cannot pair, and the command says so.
  OUTPUT: stdout is JSON and only JSON, ONE OBJECT PER LINE, because a poll must
  report transitions as they happen rather than printing nothing until the end.
  The mint line is `{"pairing":{pairingId,role,coordinator,expiresAt,status,
  qr:{version,mask,size,quietZone,errorLevel,encoding,moduleRows,moduleMeaning},
  claimToken}}`; each transition is `{"pairingStatus":{pairingId,status,
  expiresAt}}`; the last line of a poll is `{"pairingResult":{pairingId,status,
  scanned,…}}`; `--cancel` prints `{"pairingCancelled":true,"pairingId":…}`.
  `qr.moduleRows` is one string per row, `"1"` for a dark module, quiet zone NOT
  included — it is emitted so the native UI draws the SAME matrix the CLI drew
  rather than shipping a second QR encoder that could drift from this one.
  THE RENDERED QR GOES TO STDERR, never stdout, so the JSON stream stays
  machine-parseable while a human still sees the code.
  THE CLAIM TOKEN IS A SECRET and is NOT in the output. The `claimToken` JSON
  field holds a sentence saying so. The token authorizes a phone to claim this
  Mac; it lives in the connector's memory and inside the QR modules (which are
  the code the phone reads) and is never logged, never written to the
  configuration file and never placed in an error message.
  A pairing that nobody scans is NOT an error: the poll ends with
  `pairingResult.status = "expired"` and exit code 0, so a UI does not show a
  failure for a founder who simply did not scan in time.
  Pairing requires an https coordinator on both ends — the coordinator rejects
  non-https requests to its home routes and the phone's payload parser requires an
  https origin — so the `--dev-loopback` development profile cannot pair.
  The command takes NO configuration lock: it writes nothing, and blocking on the
  lock a running agent may hold would make pairing fail on exactly the machines
  that are working normally.
- `nexal wake --tunnel <100.x.y.z>` is the same request for a Mac known only by
  its secure-network address (the menu-bar peer list): `POST /api/v2/hosts/wake`
  with body `{"tunnelAddress":"100.x.y.z"}`. Each connector publishes its own
  tunnel address as the optional `tunnelAddress` in `PUT /api/v2/hosts/wake-info`
  (re-sent at least every 30 minutes). Output and errors are as for `--host`.
- `nexal wake --host <hostId>` asks the coordinator to wake another Mac on the
  network (`POST /api/v2/hosts/{hostId}/wake`, enrolled host credential, like
  heartbeat). Wake-on-LAN is a LAN broadcast and cannot cross a router, so the
  coordinator relays the request over the live presence stream to an AWAKE neXal
  Mac whose reported `lanKey` matches the target's, and that Mac sends the magic
  packet. The coordinator answers HTTP 202 `{requestId,relays,targetWakeForNetwork}`
  (any 2xx with a valid `requestId` and `0 <= relays <= 1000` is success). Success
  prints `{"requested":true,"requestId":"<uuid>","relays":<n>,"targetWakeForNetwork":<bool>}`
  — `requested` is the CLI's statement that the request was ROUTED, not that the
  target woke; watch `status.presence.online` for the target to appear.
  `targetWakeForNetwork:false` means the target last reported "Wake for network
  access" off, so the packet will probably not wake it.
  Failures exit 1 with `{"error":{"code":…,"message":…}}`:
  409 `no_wake_relay` -> code `no_wake_relay`, message
  "No awake neXal Mac on that computer's network can wake it.";
  429 `rate_limited` -> code `rate_limited`, message
  "Too many wake requests for that computer; try again in a minute.";
  404 `wake_target_not_found` -> code `wake_target_not_found`;
  503 (`feature_unavailable`, `events_unavailable`, `wake_gate_unavailable`) or an
  uncoded 404/501 from an older coordinator -> code `wake_unavailable`.
  Every other failure keeps code `connector_error`.
  Asking to wake this Mac's own host id is refused.
  `nexal wake --mac aa:bb:cc:dd:ee:ff` sends the magic packet FROM THIS MAC,
  immediately, without the coordinator or any credential (works unenrolled): UDP
  port 9 to the directed broadcast of every up, non-loopback, non-virtual IPv4
  interface plus `255.255.255.255`. It prints
  `{"sent":true,"interfaces":<n>,"attempts":[…],"skipped":[…]}`,
  where `n` counts interfaces a directed broadcast went out on (0 means only the
  limited broadcast was sent). `attempts` lists each send as
  `{interface,source,destination,bound,packets,limited,error?}` and `skipped`
  lists each unused interface as `{interface,address,reason}`; both are always
  arrays (`[]` when empty, never `null`). When nothing could be sent it prints
  `{"sent":false,"attempts":[…],"skipped":[…]}` on stdout before the usual
  error on stderr. MACs must be six hex octets with `:` or `-`
  throughout; group (multicast/broadcast) and all-zero addresses are refused.
  Exactly one of `--host` / `--tunnel` / `--mac` is required. Neither form takes the
  configuration lock, so both work while `nexal run` is up. The native app maps
  `.wake(hostId:)` to `["wake","--host",id]`.
- `nexal tunnel-check` verifies the configured binary digest/configuration and reports
  policy evidence, NOT live PQ attestation.
- `nexal self-test --samples 1000000` runs the fixed CPU workload offline with a
  five-second deadline, no coordinator, no grants, no metering and no public
  execution. It is usable in production on an actual Mac with known reserved
  memory headroom. Stop `run` first; the same exclusive process lock prevents
  concurrent self-test and leased execution. This is an explicit owner request,
  so owner activity and dispatch pause do not block the offline test.

Development-only: `init --coordinator http://127.0.0.1:8787 --dev-loopback
--dev-secrets` explicitly enables nonproduction 0600 file credentials. Both flags
are required. `run --dev-private-pull` enables the private CPU prototype only in
that development config. `run --dev-assume-idle` substitutes known synthetic
telemetry for development tests; status marks it as synthetic. No production
marketplace or incoming tunnel job dispatch is enabled in this release.
For non-Mac end-to-end tests use `enroll --code-stdin --dev-synthetic-hardware`
to register an explicitly simulated 8 GiB inventory matching synthetic run
telemetry. Without it, unknown physical memory is truthfully registered as zero
and the coordinator correctly rejects positive available-memory heartbeats.

`--listen` on init may change the port, but only numeric loopback addresses are
accepted. No tokens or enrollment codes in command arguments or environment.
Swift should invoke the CLI with separate argument strings, not through a shell.
The native UI can consume `status` JSON and invoke `pause` / `resume`; it must
not duplicate credential storage or implement a second resource scheduler.

Local API: authenticated `GET /v1/status`, `POST /v1/pause`,
`POST /v1/resume`, `POST /v1/accept-jobs`, `POST /v1/cancel`,
`POST /v1/share-while-active-on`, `POST /v1/share-while-active-off`,
`GET /v1/peers`, `GET /v1/policy` and `PUT /v1/policy`.
Use `Authorization: Bearer <admin secret>`.
The policy response and PUT request have these three required integer fields:
`{memoryLimitBytes,reserveMemoryBytes,idleSeconds}`, plus the optional upload
fields `uploadMode` (string `auto`|`manual`|`unlimited`),
`uploadLimitBytesPerSecond` and `measuredUploadBytesPerSecond`, plus the optional
`minFreeDiskBytes` (§36.4 disk reserve; absent or 0 means the reviewed 10 GiB
default, and must be 1 GiB–1 TiB when set). A body carrying
only the original three fields is still accepted and decodes as `uploadMode`
`auto` with no manual limit, so a client built before this dimension existed is
not rejected. `measuredUploadBytesPerSecond` is DERIVED: it appears in the GET
response so a read-modify-write client is not refused for echoing it, and its
value is discarded on PUT — a client cannot assert a measured rate, and a policy
update preserves whatever the agent measured. PUT requires application/json;
the 4096-byte limit, numeric-loopback binding, browser-Origin rejection and
authentication apply before mutation. Missing, duplicate, unknown, null and
noninteger fields are rejected. GET accepts no body. Status includes `resourcePolicy` and `uploadThrottle`
`{mode,effectiveBytesPerSecond,source,meteredStatus,enforced,reason}`.
`enforced` is always false in this release and says so for a reason: there is NO
bulk data upload path in the connector. `internal/bundletransfer` moves 6 KB
enrollment bundles, and the Time Machine / JuiceFS storage path is gated behind
HARDENING-PLAN §21 Step 0, so the shaper, the policy and the measurement exist and
are tested but nothing large is being throttled today. `effectiveBytesPerSecond`
is 0 only for explicit `unlimited` mode; `auto` without a measurement reports the
conservative default, never 0. `meteredStatus` is `unknown` in this release because
the macOS NWPathMonitor (`isExpensive`/`isConstrained`) bridge is not implemented;
unknown applies no metered ceiling rather than guessing in either direction. A
metered path is capped hard (64 KiB/s) and never paused, and a rate cap is NOT the
per-donor monthly bandwidth budget §16 requires — that remains unimplemented.
Persistence failure pauses the live host without applying unsaved new limits.
Status also includes `contribution`
`{withholding,conditions[],summary,ownerPaused,enforced,enforcedScope,observedAt,thermalSource,synthetic}`,
where each `conditions[]` entry is `{name,value,known,withholding,reason}` for
`power`, `thermal`, `owner activity` and `free disk` (HARDENING-PLAN §36.4, surfaced
per §26). Rules a consumer may rely on:

- `withholding` is AUTOMATIC and TRANSIENT and is NEVER the same fact as `paused`.
  `paused` is the owner's deliberate, persisted choice (`pause`/`resume`); no
  condition ever writes it, and a machine cooling down never clears it. A UI must
  render them as two different statements.
- UNKNOWN NEVER WITHHOLDS. A condition that cannot be read reports
  `known:false`, `withholding:false` and a reason saying so, because an
  unreadable probe must not silently disable every host.
- `thermal` normally reads unknown on Apple silicon and that is expected, not a
  bug: `pmset -g therm` prints nothing on a cool Mac AND on a Mac that never
  reports, so silence cannot prove either answer. Thermal is therefore
  POSITIVE-ONLY — a stated `CPU_Speed_Limit` below 100 or a nonzero thermal /
  performance warning level is believed; everything else is unknown. The
  authoritative source is Swift's `ProcessInfo.processInfo.thermalState`, which is
  not bridged yet, so thermal protection is currently INERT on that hardware and
  says so in its reason string.
- `power` treats a desktop (an `AC Power` line with no internal battery) as a
  fully known healthy state; that condition can never withhold on a Mac mini.
- `enforced` is `true`, unlike `uploadThrottle.enforced`, and `enforcedScope`
  states the limit precisely: withholding gates local job admission and sets the
  host heartbeat's "do not send me work" flag, so a withholding host stops being
  offered attempts. It does NOT gate bulk storage/upload traffic, because no such
  path exists in the connector (§21 Step 0). The heartbeat carries no "why", so the
  reason is visible locally only.
- `synthetic` is true under `run --dev-assume-idle`, which substitutes a
  development fixture (AC power, ample disk, thermal still unknown) exactly as it
  already substitutes idle/memory telemetry.

Status also includes two ADDITIVE objects for live presence and Wake-on-LAN.
Both are always present and their arrays are never `null`:

- `presence` `{connected,online[],updatedAt,detail}`. `online` is the sorted list
  of host ids the coordinator's live stream (`GET /api/v2/hosts/events`,
  WebSocket, host credential) last reported online. `connected` is true while the
  stream is open and has delivered its first snapshot. The set is RETAINED while
  disconnected, so a network blip does not make every Mac look offline — read
  `connected` before trusting `online`, and `updatedAt` (RFC 3339 UTC, `""` when
  nothing has arrived) says how old it is. `detail` is a short human reason when
  not connected (`"cannot reach the coordinator"`, `"this coordinator does not
  offer live presence yet"`, `"this Mac was removed from the network"`, `"live
  presence is not running"`, …) and `""` while connected. The text is for display,
  not a stable code. The online set is display and routing input only; it
  authorizes nothing. Reconnects use jittered exponential backoff (1–60 s); an
  older coordinator's 404 is retried every 10 minutes; after removal (event
  `host.removed` for this host or close code 4001) the stream stays down until
  `nexal run` restarts. Close code 4002 ("superseded by a newer connection from
  this host") is NOT removal: the agent waits the normal backoff and reconnects.
- `wake` `{macs[],wakeForNetwork,reported}`. `macs` are this Mac's physical
  Ethernet/Wi-Fi addresses (virtual interfaces and locally-administered — e.g.
  private Wi-Fi — addresses excluded). `wakeForNetwork` is `enabled`, `disabled`
  or `unknown`, read from the `womp` line of `pmset -g` (macOS System Settings >
  Energy > "Wake for network access"); unknown off macOS or when pmset cannot be
  read. `reported` is true only when the coordinator accepted the CURRENT facts
  via `PUT /api/v2/hosts/wake-info` `{macs,lanKey,wakeForNetwork,tunnelAddress?}`; it is false
  before the first report, after a failure, when facts changed, and against a
  coordinator that predates the route (404/503, which is not logged as a fault).
  Facts are re-read at start and every 5 minutes and sent only when they change.
  `lanKey` (not shown in status) is `hex(sha256(sorted, deduplicated IPv4 network
  prefixes of those interfaces, comma-joined))` — prefixes ONLY. It is not unique
  on its own (many homes are 192.168.1.0/24); the coordinator salts it with the
  source IP it observes on the PUT. See `internal/wol/facts.go`.
  While relaying, a connected agent sends magic packets for `wake.request` events
  that target another host (bounded to 8 MACs, de-duplicated, at most one per
  second) and logs each result.

Status additionally reports `manualAcceptanceSupported`, `ownerActivityOverride`,
optional `acceptJobsUntil`, and optional `executionBlocker`. An absent blocker is
not a promise of queued work. `/v1/accept-jobs` accepts no caller-selected duration,
workload or resource bypass. Its authenticated local owner decision is temporary.
Consent changes invalidate in-flight observations; old and out-of-order telemetry
or heartbeat responses cannot restore execution eligibility. Pausing/resuming
also requires fresh observations, and stale memory observations are not advertised.
The CLI/API policy controls are implemented; a native SwiftUI policy form is not.
Local job-dispatch endpoints deliberately fail closed until Access JWT + signed
grant + verified tunnel dispatch integration is implemented and reviewed.
# Private pager bundle relay

Opt-in CLI additions (not native menu controls):

- `bundle-receive --config ABSOLUTE_PATH --from-host HOST_ID [--path-only]`
- `bundle-send --config ABSOLUTE_PATH --transfer ID --receiver-key-sha256 PUBLIC_HASH --bundle ABSOLUTE_CLIENT_FOLDER`

Receiver generates an ephemeral ML-KEM-768 key, prints public pairing metadata
to stderr and waits up to ten minutes. Sender reads only a private four-file
pager client folder, validates it and uploads ciphertext for that named receiver.
Receiver writes a fresh private application-support folder, acknowledges the
relay and outputs a JSON receipt or path only. Neither command starts jobs,
changes enrollment, pauses the running agent or requires its exclusive config lock.
Keychain authorization may prompt on macOS. No bearer tokens or private keys
are accepted in command arguments. Full platform protocol, prerequisites and
limits: `experiments/tcp-pager/PLATFORM-DELIVERY.md` in the repository.

### Security evidence import

`nexal security-import --config /absolute/config.json --input /absolute/capture.jsonl --source-id CAPTURE_UUID --rules-version RULESET_VERSION`

Uploads normalized Suricata EVE alerts with the enrolled host credential. The
input must be a regular file, at most 16 MiB / 10,000 lines / 1,000 alerts; a line
is limited to 256 KiB. The complete capture is validated before upload. The
source ID must be an opaque capture identifier, never a filename. Keep both the
immutable capture and its source ID until all acknowledgements arrive; retrying
uses deterministic event IDs and is safe after a partial failure. Captures older
than seven days are rejected by the evidence contract. Packet payloads, paths,
IP addresses and signature prose are never uploaded. This command does not start
a scanner or perform mitigation.

### Peer telemetry

`presence.hosts[].info` additionally carries optional `cpuUsagePercent`,
`memoryAvailableBytes`, `memoryUsedBytes`, `idleSeconds`,
`lastTimeMachineBackupAt`, and `reportedAt`. Unknown metrics are omitted; a
measured zero is retained. Memory available means free plus speculative pages;
used is the conservative complement, including cached/inactive memory. CPU is a
one-second measured interval. Time Machine requires local permission to read its
latest backup. GPU utilization and exact temperature require a supported sensor
and are not invented from CPU or thermal pressure. Existing `thermal` reports
macOS thermal pressure, not a temperature. Collection is bounded, unprivileged,
and uses only fixed system executables without a shell.

### Opt-in integrity canary

`nexal canary --action status|enable|disable --config /absolute/config.json`

`enable` creates a harmless decoy only under the connector's own private
`security-canary` state directory. The running connector checks its integrity
once a minute and submits a `behavior_alert` if it changes, disappears, or is
replaced by an unsafe file type. It never inspects personal files, detects reads,
opens a honeypot network service, or automatically mitigates anything. Disabling
preserves the decoy and evidence. Re-enabling preserves its original baseline.
A persistent single-event outbox retries exactly the same event until accepted;
while a report is pending, later changes are checked after delivery rather than
queued without bound. Alerts older than the coordinator's seven-day acceptance
window remain locally pending and require operator review. `canaryStatus` and
`canaryLastCheckedAt` are separate from malware scanning status. The macOS panel
provides the same explicit enable/disable control. Updating source alone does not
enable the feature or replace/restart an installed connector.

### Opt-in network honeypot (`nexal honeypot`)

`nexal honeypot [--action status|enable|disable] --config /absolute/config.json`

`--action` defaults to `status`; any other value is an error. `enable` and
`disable` only change the persisted choice under the connector's private
`security-honeypot` state directory; the running connector opens or closes the
listeners within one 15-second tick. Every action prints the resulting state:

- `enabled`, and `status`: `disabled`, `starting` (enabled, not yet opened by the
  running connector), `listening` (every decoy open), `degraded` (some open) or
  `error` (none open).
- `ports`: `{port, service, listening, error?}` per decoy. When none have been
  opened yet, the defaults it would open are listed with `listening:false`:
  ssh 2222, telnet 2323, rdp 3389, smb 4445, vnc 5909, http 8081. These avoid the
  real macOS services (22, 445, 5900).
- `triggers`, `lastTriggeredAt`, `pendingEvents` (alerts not yet accepted),
  `suppressed` (connections not turned into alerts), and `recent`: up to 20
  `{observedAt, service, port, sourceAddress, sourceClass}`, newest first, where
  `sourceClass` is `mesh`, `lan` or `other`. `recent` is always an array.
- `description`: a fixed, user-facing explanation.

Decoys bind only this Mac's IPv4 neXal-network and private-LAN addresses, never
a public address, and loopback connections are ignored. A connection gets a short
banner, at most 512 bytes are read and discarded, and it is closed within five
seconds: nothing runs, no login is accepted and nothing received is kept. Each
connection is recorded locally; it becomes a `network_alert` only within the
limits of 20 per hour, one per source and port per hour and 20 pending, and the alert
carries a hashed source tag rather than the address. Disabling keeps alerts and
history.

### Peer exit-route setup and teardown

`nexal exit-route --tunnel 100.x.y.z [--disable] --config /absolute/config.json`

`nexal exit-route --disable --target-device UUID [--tunnel 100.x.y.z] --config /absolute/config.json`

This authenticates with this computer's host credential and configures/removes a
route scoped to the source and chosen peer. A successful enable reports
`configured:true`, `selectionRequired:true`, `autoApply:false`, and the exact
`routeId` to select with the local runtime. It does not select a route, turn off
firewalls, or claim internet egress already works. Requests and provider response
waits are bounded by 30 seconds. An `exit_route_pending` error means the durable
choice is saved but configuration is not confirmed; keep the local route off.

For teardown after a peer was removed, use `--disable --target-device UUID`.
The stable device ID takes priority and the request omits `targetTunnelAddress`,
even if a stale `--tunnel` was supplied. It cannot be used for enabling routes.
The acknowledgement's action, route identifier and device identifiers are
validated before the CLI returns success.

Peer details also report `loadAverage1m`, `loadAverage5m`, `loadAverage15m` from
macOS `sysctl -n vm.loadavg` on each regular check. These are system load averages,
not CPU percentages; compare them with core count. Unknown values are omitted
and measured zero is retained. `exitNodeStatus` reads the runtime's default-route
selection as `selected`, `not_selected`, `unavailable`, or `unknown`. Selection
does not independently prove successful internet forwarding.

### Manual Time Machine credential reveal

`time-machine --reveal-credentials` explicitly returns `host`, `share`,
`username`, and `password` for this enrolled computer's enabled gateway
assignment. It cannot be combined with `--connect` or `--dry-run`. Normal
status and setup responses remain redacted. The native app consumes this
response only for the user-triggered Reveal credentials window; do not log
or persist it. The coordinator still authorizes the credential request.

### Throwaway hosts on the network (`nexal sandbox`)

- `nexal sandbox --action list` prints `{"sandboxes":[...]}` exactly as `GET /api/v2/hosts/{hostId}/sandboxes` returns it (`hostId` is this computer's enrolled host id).
- `nexal sandbox --action connect --id <id> --kind ssh|vnc|files [--public-key-stdin]` prints the coordinator's
  `POST /api/v2/hosts/{hostId}/sandboxes/{id}/connect` response unchanged. `ssh` and `files` require `--public-key-stdin` and
  read one `ssh-ed25519` public key line from standard input; `vnc` takes none. Output contains one-time secrets.
- Failure: exit status 1 and `{"error":{"code","message"}}` on stderr. Coordinator codes pass through
  (`sandbox_not_running`, `sandbox_no_desktop`, `invalid_public_key`, `rate_limited`, ...); local ones are
  `invalid_arguments`, `public_key_required`, `invalid_public_key`, `sandbox_not_found`, `sandboxes_unavailable`.
- Authenticates with the enrolled host credential (same as `wake`) and calls only the host routes above, never
  the member routes. The coordinator acts for the computer's owner, scoped to the network the computer is enrolled
  in. An unenrolled computer fails locally with `not_enrolled`; coordinator `forbidden` means the host has no
  active owner/network.

### Peer names (`nexal peer-names`)

- `nexal peer-names --action list` prints `{"names":[{"address","name","updatedAt"}]}` exactly as
  `GET /api/v2/hosts/{hostId}/peer-names` returns it.
- `nexal peer-names --action set --address 100.x.y.z` reads the new name from standard input (the first line of
  at most 1024 bytes; surrounding whitespace is trimmed, an empty name removes it) and prints the coordinator's
  `PUT /api/v2/hosts/{hostId}/peer-names/{address}` response `{"address","name"}` unchanged.
- `--address` must be an IPv4 address in the secure-network range `100.64.0.0/10`; `list` takes no `--address`.
  A name is at most 60 characters of valid UTF-8 with no control characters.
- Failure: exit status 1 and `{"error":{"code","message"}}` on stderr. Local codes are `invalid_arguments`,
  `invalid_name` and `not_enrolled`; coordinator codes pass through. Authenticates with the enrolled host
  credential, like `sandbox`.

### Version (`nexal version`)

`nexal version` prints `{"version":"X.Y.Z"}` and reads no configuration, credential or network.

### AI inference preflight (`nexal inference preflight`)

- `nexal inference preflight [--json] [--runtime-owner-policy /absolute/owner-policy.json] [--config path]` is a
  **read-only** check behind the Mac app's "Add AI Inference Model" button. It installs nothing, downloads nothing and
  opens no network connection. Without `--json` it prints a plain-language report; with `--json` it prints one
  document with `schemaVersion` 1 (consumers must refuse an unknown version).
- Inputs: the connector's local `GET /v1/status` (owner memory cap and reserve, telemetry, mesh peers with path, latency,
  PQ state, `pathFlapsLastHour` and measured `bandwidthMbps`, and the chip/OS/memory/disk other hosts reported), this Mac's
  own details, and the MLX runtime's metadata-only `probe`. The probe runs `python -I -B <entry> probe` only after the
  interpreter and every runtime file match the SHA-256 pins in the owner policy. The policy defaults to
  `inference/owner-policy.json` beside `config.json`; a missing policy reports the runtime as `not_configured`.
- Report fields: `headline`, `machines[]` (memory, owner cap/reserve, usable bytes, disk, runtime state, eligibility),
  `links[]` (path, latency, bandwidth, PQ, flaps, quality; measured values are absent when unmeasured),
  `models[]` (verdict `runs_now`, `fits_single_host_blocked`, `fits_sharded_only` or `does_not_fit`, with reasons),
  `recommendation` (largest runnable catalog model, with `howToUse`), `sharing`, `blockers[]` (each with a fix),
  `gaps[]` (what could not be seen) and `assumptions[]`.
- Memory fit is decided by `pool.PlanMLX`. Catalog memory figures are **estimates** from parameter count and bits per
  weight. The embedded catalog is unpinned; `inference/pins.json` (written by `nexal inference pin`) is merged over it
  and a model is `installable` only when fully pinned. `installBlockedReason` states exactly what is missing. The
  `catalog-not-pinned` blocker is reported only while no entry is installable. Each `models[]` entry also carries
  `downloadBytes` (additive, no schema bump): the sum of the pinned file sizes, omitted when the model is unpinned.
- `fits_sharded_only` is a planned layout only: multi-host execution is not available (`sharing.multiHostExecution` is
  always `"unavailable"`). Other Macs' owner policy, MLX runtime state and peer-to-peer links are not visible remotely and
  are reported as assumptions or gaps.
- Failure: exit status 1 and `{"error":{"code","message"}}` on stderr for bad flags. A connector that is not running is a
  finding in the report (`connector-unreachable`), not a command failure. Typical output is 15-30 KB.

### AI inference model management (`nexal inference pin|install|status|verify|remove`)

Second half of "Add AI Inference Model". Common rules: `--config` is optional everywhere and the inference directory
is `inference/` beside `config.json` (`<dir>`). The model id comes first (`<model-id> [flags]`) or after the flags.
Exit status is `0` on success and `1` on any failure; on failure stderr carries the standard
`{"error":{"code","message"}}` document. Nothing here ever writes `owner-policy.json` or `runtime-config.json`, and
nothing here claims a model is runnable. Only `pin` and `install` use the network, and only to `huggingface.co`,
`*.huggingface.co` and `*.hf.co` over https (no credentials ever sent, at most 5 redirects, every redirect hop re-checked against that
allowlist, http and foreign hosts refused).

Layout: `<dir>/pins.json` (0600), `<dir>/models/<id>/` (0700; files 0400; the runtime model directory),
`<dir>/models/.<id>.partial/` (an interrupted download, kept for resuming), `<dir>/receipts/<id>.json` (0600; the
install receipt, deliberately outside the model directory because the runtime rejects undeclared files in it).

**`nexal inference pin <model-id> --revision <40-hex> [--repo owner/name] [--json]`** (maintainer/owner step; needs
network). `--revision` must be a 40-hex commit; a branch, tag or ref is refused with `mutable_revision` before any
request. It reads the Hub metadata at that exact commit (the commit must resolve to itself; gated/private repos are
refused), lists the top-level tree, downloads only allowlisted files (`config.json`, `tokenizer.json`,
`tokenizer_config.json`, `generation_config.json`, `special_tokens_map.json`, `added_tokens.json`,
`model.safetensors.index.json`, `model(-NNNNN-of-NNNNN).safetensors`), hashes them, cross-checks each LFS digest the Hub
lists, reads the license and the architecture facts from `config.json`, and merges the result atomically into
`<dir>/pins.json`. The hfRepo default is the catalog's; the catalog's repo names are conventional and unverified, so pin
fails with `repo_not_found` if one is wrong (use `--repo`). Metadata is checked exactly as the runtime does
(`auto_map`, `model_file`, `trust_remote_code`, `_name_or_path`, any `*_file`/`*_path` key; duplicate JSON keys;
tokenizer class; weight index targets): a hit is reported as `blockers[]` with error `remote_code_metadata`, nothing is
written and the files are never sanitized. `--json` prints one document:
`{"schemaVersion":1,"modelId","hfRepo","revision","license","modelType","arch":{"layers","kvHeads","headDim","hiddenSize","intermediateSize","vocabSize"},"files":[{"name","size","sha256"}],"ignored":[],"totalBytes","blockers":[{"file","key","detail"}],"overlayPath","wrote":true,"pin":{...pins.json entry...},"commit":["what to commit/copy"]}`
(on a blocker refusal the same document is printed with `"wrote":false` and the command exits 1). Error codes:
`mutable_revision`, `model_not_found`, `invalid_arguments`, `repo_not_found`, `repo_not_public`, `revision_mismatch`,
`license_missing`, `unsupported_files`, `bad_remote_path`, `lfs_mismatch`, `size_overflow`, the network codes
(`network`, `http_status`, `host_not_allowed`, `redirect_refused`, `insecure_url`), `config_invalid`,
`tokenizer_not_approved`, `index_mismatch`, `remote_code_metadata`, `cancelled`.

**`nexal inference install <model-id> [--json]`** requires an installable pin. Checks first (no download): the model is
in the catalog, fully pinned, the preflight verdict for **this** Mac is not `does_not_fit`/`fits_sharded_only` and the
model fits this Mac (not only a peer), and free disk covers the remaining bytes plus the owner's free-space floor.
Then, one file at a time: HTTPS GET of `https://huggingface.co/<repo>/resolve/<revision>/<file>`, size capped at the
pinned size, `<file>.part` resumed with `Range` (a server that ignores it restarts the file), SHA-256 verified before the
atomic rename, a mismatch deletes the partial file, cancellation (SIGINT/SIGTERM) keeps it. Files go to
`models/.<id>.partial/`, then `nexal-model-manifest.json` (runtimes schema 1: `schema_version`, `model_id`, `revision`,
`license`, `model_type` from the catalog architecture, `files`, and the six-key `memory` block from the catalog
**estimate**, with `weights_bytes` never below the real weight files) is written, the directory is checked to hold exactly
the declared files, and it is renamed to `models/<id>/`. The install receipt (it records `estimatedMemory`, the revision, every file hash, the manifest SHA-256, the time and the
owner's next steps) is written to `receipts/<id>.json`: `{schemaVersion,modelId,state:"installed_unmeasured",estimatedMemory:true,hfRepo,revision,license,modelType,installedAt,dir,manifestSha256,manifestBytes,memory,files[],totalBytes,warnings[],nextSteps[]}`.
Final state is always `installed_unmeasured`: the owner must still measure memory, write `runtime-config.json`, pass
`verify-model` and the release gates (`nextSteps` / `howToUse` list the real runtime commands with placeholder owner
paths, and state that there is no chat/web UI and no multi-host execution yet).

With `--json`, stdout is NDJSON, one object per line, in this order (`progress` is throttled to about 4 per second but
every file always ends with a `progress` where `bytes == total`):

```
{"event":"start","modelId","totalBytes"}
{"event":"progress","file","bytes","total","overallBytes","overallTotal"}   (repeated)
{"event":"verified","file"}                                                  (after each file's last progress)
{"event":"done","modelId","dir","manifestSha256","state":"installed_unmeasured","howToUse":["..."]}
{"event":"error","code","message","fix"}                                    (instead of done; also exits 1)
```
A refusal before downloading emits only `error`. Without `--json` the same events print as text. Error codes:
`invalid_arguments`, `model_not_found`, `not_installable` (message = exactly what the pin lacks), `preflight_failed`,
`host_unknown`, `does_not_fit`, `sharded_only`, `disk_low`, `disk_unknown`, `locked`, `already_installed`,
`model_dir_exists`, `bad_file_name`, `mutable_revision`, `hash_mismatch`, `size_overflow`, `size_mismatch`,
`download_incomplete`, `bad_range`, `file_not_found`, `repo_not_public`, `network`, `http_status`, `host_not_allowed`,
`redirect_refused`, `insecure_url`, `unexpected_file`, `receipt_failed`, `cancelled`, `io_error`.

**`nexal inference status [--json]`** (offline, cheap): lists installed models from receipts and re-checks only presence,
type, mode and size (a same-size change is only found by `verify`).
`{"schemaVersion":1,"inferenceDir","models":[{"modelId","displayName"?,"state","revision","hfRepo","license","bytesOnDisk","installedAt","dir","manifestSha256","estimatedMemory","problems":[]}],"incomplete":[{"modelId","dir","bytesOnDisk"}]}`;
`state` is `installed_unmeasured`, or `damaged` when `problems` is non-empty (or the receipt is unreadable).

**`nexal inference verify <model-id> [--json]`**: re-hashes every file and the manifest against the receipt.
`{"schemaVersion":1,"modelId","ok","full":true,"state","revision","files":[{"name","status"}],"problems":[]}` with
`status` one of `ok`, `missing`, `size_mismatch`, `hash_mismatch`, `not_regular`, `bad_mode`, `unexpected`. Exit 1 with
code `verify_failed` when `ok` is false (the document is still printed); `not_installed` when no receipt exists.

**`nexal inference remove <model-id> [--yes] [--json]`**: deletes only `models/<id>`, `models/.<id>.partial` and
`receipts/<id>.json`. Without `--yes` it deletes nothing and fails with `confirmation_required`. Ids are validated
(`invalid_arguments` for `..`, separators, etc.); a symlink in any of those places is refused (`path_escape`) and never
followed. `{"schemaVersion":1,"modelId","removed":["path",...]}`; `not_installed` if there was nothing to remove.

### Diagnostic mode (`nexal diagnostics`)

- `nexal diagnostics [--on|--off|--status] [--config path]` creates or removes `diagnostics.enabled` next to
  `config.json` and prints `{"enabled","logDirectory","agentLog","diagnosticsLog","appLog","pollSeconds"}`.
  A running agent applies the flag within `pollSeconds` (3) without a restart: its log level becomes Debug and
  every record is also written to `diagnosticsLog` (`~/Library/Logs/Nexal/diagnostics.log`, 5 MiB, one
  rotation `.1`). Turning it off restores the configured level (Info; Debug for development profiles).
- `nexal diagnostics --bundle /absolute/path.txt` additionally writes a redacted plain-text bundle (0600) and adds
  `"bundle"` and `"bundleBytes"` to the output: versions, OS, mesh runtime version and per-peer link/PQ evidence,
  the agent's `/v1/status` summary (requires the running agent; otherwise "unavailable"), Wake-on-LAN counts
  (MAC count, LAN-key prefix count, wake-for-network, last report accepted — never the MACs or prefixes), and the
  tails of `agent.log`, `diagnostics.log` and the Mac app's `app.log`. Tokens, setup keys, passwords, private
  keys, URL credentials, MAC addresses and long key-like strings are redacted.
- Neither form contacts the coordinator. Records never carry tokens, setup keys, credentials or private keys.
