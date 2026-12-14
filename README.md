# console-xconnect

A small patch panel for labs: joins pairs of byte-stream endpoints (console sockets first)
from a cable list in an environment variable, so console cabling is visible in a
containerlab topology.

It knows nothing about the devices it connects. Every endpoint is a listener owned by
something else (a device's console, a console server's serial port); console-xconnect
only dials them and copies bytes between the two ends of each cable.

## Cables

Cables are listed in `XC_CABLES`, one per line:

```
# A (console server port)   Z (what it reaches)
og1/port01                  ceos1/console
og1/port02                  unix:/run/lab/router2.sock
```

- Each line is `A Z`. A is the console server's port and Z is what it reaches. A swapped
  pair can't be detected from the paths, so getting it right is up to you.
- `node/name` is short for `unix:/consoles/node/name.sock`. `unix:PATH`, with an absolute
  PATH, is accepted anywhere.
- LF or CRLF line endings. Blank lines and lines starting with `#` are ignored.
- Each line has exactly two whitespace-separated fields: no inline comments, quoting or
  escapes.
- After expansion, an endpoint may be used only once, a cable can't connect an endpoint to
  itself, and socket paths can be at most 107 bytes.

Errors are reported with line numbers and the whole list is rejected (exit status 2).
If `XC_CABLES` is unset that's an error; if it's set but lists no cables, console-xconnect
logs a warning and idles until stopped.

Only `unix:` endpoints are supported so far.

## Behaviour

For each cable, console-xconnect:

1. connects to Z, then to A, so A sees a connection (carrier, on a console server port)
   only when the whole cable is up;
2. copies bytes both ways until either end disconnects;
3. then closes both ends, discarding anything in flight, and tries again.

Both ends are read continuously. If an end stops reading, up to 1 MiB waits for it; beyond
that, bytes are dropped rather than holding up the other end, as on a serial line without
flow control. Drops are logged.

Connection attempts time out after 5 seconds, including connecting A while Z is held; if A
can't be connected, Z is released. Retries back off from 250 ms to 5 s. Cables are
independent: one end going away only affects its own cable.

console-xconnect never creates or removes sockets. The listener on each socket decides
whether to admit a connection (for example, a console that already has a client); a
listener that closes the connection straight away is retried with backoff. Repeated
failures, and connections that keep dropping straight away, are logged once rather than on
every retry.

The cable list is read once at startup. To recable, change `XC_CABLES` and restart
console-xconnect; every cable is unplugged and replugged.

## Running

```sh
go install github.com/philsphicas/console-xconnect@latest
XC_CABLES='og1/port01 ceos1/console' console-xconnect
```

It logs connects, disconnects and failures to stderr and stops cleanly on SIGINT or
SIGTERM. `console-xconnect -version` prints the version.

## License

MIT
