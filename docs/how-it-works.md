# How it works

The container driver's flow, as pseudocode: what it does, in what order, and
what it talks to. It is kept in step with the code: a change to the driver's
flow updates its pseudocode here in the same change. The rest of BuildWarden,
`warden`, the session and collector, the relay and `warden-io initialize`, is
in BuildWarden's
[How It Works](https://buildwarden.github.io/buildwarden/concepts/overview.html).

## Container driver (`internal/container`, `cmd/warden-driver-container`)

```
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
resolve the relay image (the kit's driver/relaysource) and verify it
    relay_image unset in a dev build, or "dev" in any build: build it from
    source (below); a relay image named: pull it as given, no fallback;
    else the release's tag
allocate the per-build network (host lock "network", one HOME's builds):
    for each /29 of 100.64.87.0/24, once: network create warden-<id> on it
    (refused -> next block); read every network the runtime has (network
    ls, then one network inspect with the runtime's template); another
    network on an overlapping subnet -> remove ours, "[warden] network
    <cidr> was also created by <other> at the same time; trying the next
    /29", pause 0-100 ms, next block; none -> keep it. A failed reading
    is read again, whole, after the pause, up to 5 readings, each retry
    reported; the fifth failed -> remove ours, fail; none left -> fail,
    fix: warden clean
start the relay container on that network; report relay-started

isolate:
    holder := run warden-holder              # does nothing; owns the network
              --network <build net> --cap-drop ALL --read-only
    run --privileged warden-netns            # joins the holder's namespace,
        --network container:<holder>         # applies iptables, exits:
                                             # 80/443/53 -> relay, all else DROP

deliver:
    build := create <your FROM image>        # created, NOT started
             --network container:<holder>    # inside the isolated namespace
             --user 0
             --entrypoint /.warden/warden-io  initialize --gateway=<relay> --workdir=/work
    cp - build:/  <  tar{ /.warden/warden-io, mode 0755 }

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

A build from source, the relay of a dev build and its executor and holder:

```
root := first directory above the driver's executable whose go.mod
        declares github.com/buildwarden/buildwarden-driver-container whole;
        the working directory is never looked at
none -> fixable error naming the package, "<executable> (version dev) is
        not inside a buildwarden-driver-container source tree"; nothing is
        created
in root, GOOS=linux CGO_ENABLED=0, for the host's architecture:
    go build github.com/buildwarden/buildwarden/cmd/relay      -> image warden-relay:<build id>
    go build github.com/buildwarden/buildwarden/cmd/warden-io  -> the staged executor
    go build ./cmd/warden-pause                                -> image warden-holder:<content hash>
```

The relay and the executor are the kit's, at the version `go.mod` pins. A
stamped driver takes `warden-io` from beside its own executable when it is
there, else builds it the same way.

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
