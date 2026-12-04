# The stats site and the demo parser

Match history, player profiles and the demo files, read from the plugin's own `gpp.db`, plus what the
demos say that the plugin cannot count: aim, duels, utility, per-gun numbers and the round-by-round
story. One Go module, two programs:

    cmd/gpp-web            the site: reads gpp.db and the parser's database, writes nothing
    cmd/gpp-demostats      the parser: demos in, its own SQLite database out
    internal/gppdb         every read of gpp.db; its tests build the schema from StatsStore.cs
    internal/demostats     demo -> Timeline (parse.go, the only file that knows demoinfocs) -> stats
    internal/statsdb       the parser's database: schema, write, and the site's reads
    internal/site          routes, the generic stat table, templates
    internal/visibility    map-mesh line of sight; see below
    assets/site.css        the one stylesheet, embedded in gpp-web

Pages: `/` matches, `/match/{id}` with tabs Overview, Aim, Duels & utility, Guns and Rounds,
`/match/{id}/player/{steamid64}` one player's match, `/players`, `/player/{steamid64}` with tabs
Overview, Aim, Guns and Matches, `/demos`, `/healthz`. Every stat column carries its definition as a
tooltip, and the Aim, Duels and Guns tabs print them under the table: that copy lives in
`internal/site/metrics.go` and changes with the stat.

## Build and test

    export PATH=$HOME/.local/share/toolchains/go1.27.4/bin:$PATH
    cd web && go test ./...
    CGO_ENABLED=0 go build -o gpp-web ./cmd/gpp-web
    CGO_ENABLED=0 go build -o gpp-demostats ./cmd/gpp-demostats

Both are static binaries (pure-Go SQLite), so building here and copying them to the VM is the deploy.
`gpp-demostats show some.dem` prints one demo's table without touching a database. Both it and the
backfill read meshes from `GPP_MESHES` when it is set; see Line of sight.

## What a demo counts

- **Only the match.** A GPP demo opens at the map load, so it holds the draft warmup, the knife round
  (a real round with warmup off), the side choice and the ready warmup. The match is the non-warmup
  rounds that end after the last `begin_new_match`, which GPP's go-live restart fires.
- **The plugin's score is the check.** A demo whose live rounds do not add up to the match's score is
  stored as `mismatch` with nothing else, and the match shows the plugin's own counts. Kills, assists
  and headshots agree with `gpp_players` exactly on the matches checked; damage reads a little lower,
  because over-damage on a killing blow is not counted.
- **A bot in a live round makes it a test run**, stored as `bots` with nothing else. GPP writes no
  row for a bot and `count_bots` stays off, so a real pug never has one. The site leaves test runs out
  of every list and total, and so a match with fewer than six players that no clean demo vouches for:
  the bot runs from before demos were recorded (`internal/site/testruns.go`).
- **Players are read off the controller and pawn entities, not demoinfocs' Player objects**, which go
  stale for a player who reconnects into another slot and hand their kills to someone else. An event's
  `userid`, the spotted mask's bits and a controller's entity index minus one are all the same slot.
- **Accuracy is the engine's own.** Every shot's `CMsgTEFireBullets` carries the direction it left in
  (recoil included, spread not), its recoil index and its inaccuracy. A gun's floor is the lowest
  inaccuracy seen standing still, kept per weapon in the `weapons` table; a shot within 1.25x of it was
  not penalised. That is what clean shots and counter-strafing measure, with no movement-speed table.
- **First sight is line of sight on the map's mesh** (`internal/demostats/sight.go`): the chest or
  the head clear from the spotter's eyes, inside 45° of their yaw, not flashed. The spotted flag
  counts as well, and is all there is for a sightline through a smoke or a map with no mesh. Snap,
  time to damage and crosshair placement are measured from that first sight, snap and time to damage
  only up to 2 s, and are left out of a fight that was already under way: the attacker had hurt that
  enemy, or fired within 10° of them, in the 500 ms before.

## The demo database

`gpp-demostats backfill` walks `GPP_DEMOS`, links each file to its match in `GPP_DB` and parses what is
not already in `GPP_STATS` at the current `statsdb.Version`. A demo links by the `demo` column the
plugin writes on `gpp_matches`; an older one links by its name (`demo_name_format`'s default) and the
nearest `ended_at`. It takes a lock, so overlapping runs are harmless, and a run with nothing new does
nothing. `-only FILE` does one file, `-reparse` ignores what is stored, `-dry` changes nothing.

**Bump `statsdb.Version` when a stat's definition changes**: the next backfill re-parses every demo.
A parse is about 20 s and 500 MB per match, or 50-60 s and 1.2 GB with a big map's mesh loaded unless
`GOMEMLIMIT` holds the heap down: at 750MiB it peaks near 800 MB, at no cost in time.

## Deploying it

Two units and a trigger on the game VM, as `gppweb`. The parser writes its own database in its own
state directory; the site reads that and GPP's snapshot, and nothing else.

    # /etc/systemd/system/gpp-web.service
    [Unit]
    Description=GPP stats site
    After=network-online.target

    [Service]
    User=gppweb
    SupplementaryGroups=steam
    Environment=GPP_DB=/var/lib/gpp-web/gpp.db
    Environment=GPP_STATS=/var/lib/gpp-demostats/stats.db
    Environment=GPP_DEMOS=/home/steam/cs2/game/csgo/gpp-demos
    Environment=GPP_LISTEN=192.168.88.114:5057
    ExecStart=/opt/gpp-web/gpp-web
    Restart=always
    RestartSec=5
    NoNewPrivileges=true
    ProtectSystem=strict
    ProtectHome=read-only
    PrivateTmp=true

    [Install]
    WantedBy=multi-user.target

    # /etc/systemd/system/gpp-demostats.service
    [Unit]
    Description=Parse new GPP demos into the stats site's database

    [Service]
    Type=oneshot
    User=gppweb
    SupplementaryGroups=steam
    Environment=GPP_DB=/var/lib/gpp-web/gpp.db
    Environment=GPP_STATS=/var/lib/gpp-demostats/stats.db
    Environment=GPP_DEMOS=/home/steam/cs2/game/csgo/gpp-demos
    Environment=GPP_MESHES=/var/lib/gpp-demostats/meshes
    Environment=GOMEMLIMIT=750MiB
    ExecStart=/opt/gpp-web/gpp-demostats backfill
    StateDirectory=gpp-demostats
    Nice=19
    CPUQuota=100%
    IOSchedulingClass=idle
    MemoryMax=1G
    NoNewPrivileges=true
    ProtectSystem=strict
    ProtectHome=read-only
    PrivateTmp=true

    # /etc/systemd/system/gpp-demostats.path
    [Path]
    PathChanged=/home/steam/cs2/game/csgo/gpp-demos

    [Install]
    WantedBy=multi-user.target

The parser shares the box with a live server, hence one core at the lowest priority: a pug that
starts while the last one's demo is being read must not notice. The path unit starts it when GPP moves
a finished demo into place; the backfill is idempotent, so a spurious trigger costs one directory list.

- **Point `GPP_DB` at the plugin's `stats_snapshot`, not at the live database.** A read-only reader of a
  WAL database still has to create its `-shm` beside it, and the reader has no business holding a write
  bit next to a live `Gpp.dll`. The snapshot is a `VACUUM INTO` copy in rollback-journal mode, taken the
  moment each write commits. It is replaced by a rename, which is why both programs open it per use
  rather than holding a connection to the old file.
- `GPP_STATS` and `GPP_DEMOS` are optional for the site: without them the match pages show the
  plugin's own counts and say why.

The site holds no secret and no write path. It does expose every player's SteamID64 and name, so it
belongs behind the proxy you already trust, not on the open internet by itself.

## Line of sight

    internal/visibility           Load(mesh) and (*Mesh).Visible(from, to), a BVH over triangles
    internal/visibility/extract   vpk, compiled resource, binary KV3 and Rubikon physics readers
    cmd/gpp-mesh                  map vpk or workshop item -> sight-blocking mesh
    cmd/gpp-viscompare            the stats' sight rule against the spotted flag over a demo
    build-meshes.sh               gpp-mesh over every map a server has

    sh build-meshes.sh ./gpp-mesh /home/steam/cs2 /var/lib/gpp-demostats/meshes
    gpp-viscompare -demo match.dem -mesh /var/lib/gpp-demostats/meshes/de_dust2.mesh

The mesh file is awpy's `AWMH` layout, so awpy-data's published meshes load here too. Meshes and demos
are build output, not source: never commit them. Map vpks are readable by `steam` and root, not
`cs2`, so build them with sudo.

- **A mesh is named for the map as the engine names it**, which is what demos carry and what the parser
  looks up: `de_prob_mill`, `de_tuscan_d`, not the pool's name or the workshop id. A workshop item
  wraps its map as a nested `maps/<map>.vpk`, sometimes split into `_dir.vpk` and numbered chunks;
  `gpp-mesh` opens both and says which map it found.
- **Check a new map before trusting it**: `gpp-viscompare` on one of its demos. On a sound mesh the
  line is clear at the tick before 95-99% of clean gun kills, and "mesh-only" agreement is about 1%
  of samples. A mesh-only share in the tens of percent means walls are missing - a surface the
  filter drops that is not see-through on that map.

- **The mesh is the map's `world_physics` and nothing else.** Smokes, players and anything an entity
  places (`func_brush`, props) are not in it, and a CS2 update that ships a new map vpk means a new mesh.
  `gpp-mesh` drops clip brushes, sky, `passbullets`, glass and chain-link; grates and railings stay, so
  they block sight that the game allows.
- **Bit `n` of a pawn's `m_bSpottedByMask` is the player whose controller entity index is `n + 1`.**
  The flag is set only while the spotter faces the target and is not flashed, rises a median 250-350 ms
  after mesh line of sight, and was unset at the kill tick for a quarter of clean gun kills.
  [SOURCE: measured with `gpp-viscompare` on pug demos across 14 maps, CS2 1.42.0.1, 2026-12-04]
