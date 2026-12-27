# How it works

The container driver's flow, as pseudocode: what it does, in what order, and
what it talks to. It is kept in step with the code: a change to the driver's
flow updates its pseudocode here in the same change. The rest of BuildWarden,
`warden`, the session and collector, the relay and `warden-io initialize`, is
in BuildWarden's
[How It Works](https://buildwarden.github.io/buildwarden/concepts/overview.html).

## Container driver (`internal/container`, `cmd/warden-driver-container`)

```
the driver embeds no warden-io (a plain go build) -> probe, run and doctor
    are refused, fixable, before anything else; describe, reap, clean and
    attach use none
resolve the runtime (--runtime, WARDEN_CTR_CLI, [driver.container] cli, else
    the first of finch, podman, docker that is up; any other value is
    refused before anything is run) and write it to the state file
    the check: docker/podman `version --format {{.Server.Version}}`; finch
    on macOS and Windows `finch vm status` (Running is up; Stopped,
    Nonexistent, a failure, another word or no answer is not; it never
    starts the VM), on Linux (no VM) `finch version`; by runtime.GOOS,
    never a fallback
    detection asks each candidate its check, 3 s each, for every command,
    doctor included; none up and finch's VM Stopped: run and its probe take
    finch, its start pending, when [driver.container] start_finch_vm is
    true (unset = true); false -> detection's error naming the state and
    the setting, in the probe. clean, reap and attach never take it
    probe: a named runtime not on PATH -> fixable error naming where it was
    named, before any output directory exists; no engine call (a named
    finch is asked nothing, whatever start_finch_vm says); detection is
    not tried in its place
    build: a named runtime's first engine call is its check (10 s); it
    fails -> fixable "installed but not running", start hint, warden doctor
    build, finch with a VM (named, or detected with its start pending):
        state := finch vm status (10 s)
        Running -> go on
        Stopped, start_finch_vm true -> print "finch's VM is stopped;
            starting it (finch vm start), as [driver.container]
            start_finch_vm is true (<the default | in <file>>)"; run
            `finch vm start`, output on the driver's stderr, no deadline
            but the build's context; it fails, or state is not Running
            after it -> fixable "did not start", fix: finch vm start by
            hand. The VM is left running
        Stopped, start_finch_vm false -> fixable "its VM is not running
            (`finch vm status`: Stopped)", fix names the setting and file
        Nonexistent -> fixable, fix: finch vm init; anything else ->
            fixable quoting what finch printed; never started
        (the output directory is left after any of these, as after any
        failed build)
    doctor: a named runtime: its check (10 s); not on PATH, failing or not
    answering -> blocked with the fix. None named: detection, as above, and
    the runtime it chooses is not asked again; none up -> each installed
    candidate asked again, in detection's order, 10 s each: the first that
    answers -> blocked, "running but answered after more than 3 s", fix:
    name it; none -> detection's error and start hint. At most 45 s:
    3 x 3 s + 3 x 10 s = 39 s, plus up to 1 s per query (WaitDelay)
    doctor, finch with a VM: never starts it. Stopped and start_finch_vm
    true -> "container runtime: finch" and the line "finch's VM is
    stopped; a build starts it (...); to start it now: finch vm start",
    not blocked (detected: before any re-ask, as the build would take it);
    Stopped and false -> blocked with the build's error; Nonexistent or
    unknown -> blocked. Detected finch is re-asked only when its 3 s query
    timed out; the re-ask says Running -> the slow hint above; Stopped and
    start_finch_vm true -> blocked, "answered `finch vm status` (Stopped)
    after more than 3 s", fix: name it (builds naming nothing skip it)
the engine (probe of run, run, doctor; not clean, reap, attach):
    docker: DOCKER_HOST, else `docker context inspect` (DOCKER_CONTEXT or
    the current context); podman: CONTAINER_HOST, else, on Linux with no
    CONTAINER_CONNECTION, `podman info --format
    {{.Host.ServiceIsRemote}}`: false -> podman itself; true -> as below;
    anything else -> fixable "could not tell where the podman engine is";
    else `podman system connection list` (CONTAINER_CONNECTION's or the
    default; on Linux, no default -> the service's default socket,
    /run/podman/podman.sock or $XDG_RUNTIME_DIR/podman/podman.sock
    rootless); finch: local
    unix://, npipe://, fd://, or ssh/tcp/http(s) to loopback -> local
    anything else, or no endpoint -> fixable "build link: engine: the
    <rt> engine is at <endpoint> (<source>), not on this machine"; the
    probe fails before any output directory; doctor is blocked, a named
    runtime's engine checked before its version query
    doctor prints, after the runtime's line, "build link: engine: sound
    (<endpoint>)" and, for each part below, "build link: <part>: made by
    each build and checked before it starts"
the relay's settings (probe of run, run, doctor), nothing downloaded:
    relay_image set (WARDEN_RELAY_IMAGE and [runtime] relay_image included):
        "dev", or not an image reference -> refused
        relay_source, relay_shapes or relay_verify set too -> refused,
            naming both places
    else relay_shapes and relay_verify are checked by the kit
write the embedded warden-io into the work directory
resolve the holder and sidecar images (below), first, so that a dev driver
    outside its source tree fails with nothing downloaded or built
resolve the relay's image, and try no other:
    relay_image set -> the engine has it: use it; else pull it
    else relaysource.Get (the kit's) of relay_source (unset: the release
        the driver pins), relay_shapes (its one entry and default
        binary:linux/native: Linux, the host's architecture) and
        relay_verify (unset: no check): the binary, in the work directory
        tag := warden-relay-image:<the whole SHA-256 of
            images/relay.Containerfile and the binary>
        the engine has tag, or build it: FROM scratch, the binary as
            /relay, user 65532; kept after the build
allocate the per-build network (host lock "network", one HOME's builds):
    for each /29 of 100.64.87.0/24, once: network create --driver bridge
    --subnet <it> [--ipv6=false; not finch] warden-<id> (refused -> next
    block); read every network the runtime has (network
    ls, then one network inspect with the runtime's template); another
    network on an overlapping subnet -> remove ours, "[warden] network
    <cidr> was also created by <other> at the same time; trying the next
    /29", pause 0-100 ms, next block; none -> keep it. A failed reading
    is read again, whole, after the pause, up to 5 readings, each retry
    reported; the fifth failed -> remove ours, fail; none left -> fail,
    fix: warden clean
start the relay container on that network, the same way for both images:
    --read-only --cap-drop ALL --security-opt no-new-privileges
    --sysctl net.ipv4.ip_unprivileged_port_start=0   # it binds 53, 80, 443
    <image> --mode=container --claim-addr=0.0.0.0:8301 --build-if=eth0
    not started -> its container removed; an entry point that cannot be run
        -> fixable, naming the setting

isolate the relay:
    run --rm --privileged warden-netns       # in the relay's namespace:
        --network container:<relay>          # IPv6 off, ip6tables DROP; out:
                                             # loopback, replies, 53 to its
                                             # resolv.conf's nameservers; REJECT
                                             # loopback elsewhere, 0/8, RFC 1918,
                                             # 169.254/16, 224.0.0/24,
                                             # 100.100.100.200, 100.64.87.0/24;
                                             # the rest ACCEPT; dumps the
                                             # namespace before and after them,
                                             # and prints each nameserver it
                                             # opened
    the relay's container has stopped, before or after it -> fixable "the
        relay (<image or source>) stopped as it started, exit code <n>",
        with the last lines of its log
    no nameserver opened (IPv4 ones only are) -> fixable
    relay reference := the dump after, less each line of the dump before
        but the frame (tables, chains, policies) and docker's resolver (nat
        rules to or from 127.0.0.11)

isolate the build:
    holder := run warden-holder              # does nothing; owns the network
              --network <build net> --cap-drop ALL --read-only
    run --rm --privileged warden-netns       # in the holder's namespace:
        --network container:<holder>         # IPv6 off; flush the runtime's
                                             # rules, legacy and nftables;
                                             # nat 53/80/443 -> relay; out:
                                             # loopback but 127.0.0.11, the
                                             # relay on 53, 80, 443, 8300,
                                             # replies; in: loopback, replies;
                                             # all else DROP

deliver:
    build := create --cap-drop NET_RAW       # created, NOT started
             --security-opt no-new-privileges
             <your FROM image>
             --network container:<holder>    # inside the isolated namespace
             --user 0
             --entrypoint /.warden/warden-io  initialize --gateway=<relay> --workdir=/work
    cp - build:/  <  tar{ /.warden/warden-io, mode 0755 }

check the build link (each read with the runtime; the first unsound part ->
fixable "build link: <part>: <what>"; teardown; the build never starts):
    build network: network inspect: the /29 alone, no IPv6; `container ls
        -a --filter network=`: the holder and the relay alone
    build namespace: the sidecar's dump of it (iptables-legacy-save,
        ip6tables-legacy-save, nft list ruleset, the IPv6 sysctls) equals
        the dump of the same script applied in a `--network none` namespace
    build container: container inspect (finch: --mode=native): no NET_RAW
        or NET_ADMIN, not privileged, no-new-privileges, no namespace of
        the host's, no mount but the image's VOLUMEs, no device
    relay namespace: the sidecar's dump of it equals the relay reference
    all of it comes before relay-started, so a refusal is DRV-54's first row

report relay-started, with claim_values.upstream_dns := the nameservers
    the sidecar opened: the relay reads no resolver configuration; the claim

start:
    start build                              # warden-io initialize runs as PID 1

watch:
    <runtime> container wait warden-build-<id>   # by name, a child of the driver
    wait for the session's completion, or the container exiting without one
```

`clean` keeps a build whose lock is held, or whose waiter, `<runtime> container
wait warden-build-<id>` in one `ps -A -ww -o pid=,ppid=,args=` listing, runs
under a live `warden-driver-container`. A waiter whose driver was killed is
orphaned and keeps nothing; no other process that names the build counts. With
no `ps` (Windows), only the locks keep a build.

The image's own `ENTRYPOINT` never runs, and nothing from the image exists
until the network is already isolated. A release sets the holder and sidecar
images, which it publishes, and runs them by digest; with none set, the
driver builds them from its embedded Containerfiles and tags them by content
hash.

A dev driver's holder:

```
root := first directory above the driver's executable whose go.mod
        declares github.com/buildwarden/buildwarden-driver-container whole;
        the working directory is never looked at
none -> fixable error naming ./cmd/warden-pause, "<executable> (version dev) is
        not inside a buildwarden-driver-container source tree"; nothing is
        created
in root, GOOS=linux CGO_ENABLED=0, for the host's architecture:
    go build ./cmd/warden-pause  -> image warden-holder:<content hash>
```

The executor, `warden-io`, is the kit's, at the version `go.mod` pins, for
Linux and the architecture the driver is built for. `make build` compiles it
and embeds it in the driver, stamped or not, which looks for it nowhere else.
No build compiles it or a relay.

`warden shell` does the same with `initialize --hold`, starts the same waiter,
whose exit it does not report, and opens a shell in the held environment once
setup is done; the session ends when warden stops it.

## Namespace holder (`cmd/warden-pause`)

```
warden-pause:
    wait for SIGTERM or SIGINT
    exit 0
```

It runs before the container driver's network is isolated, so it has no
network code, no shell, and no capabilities.
