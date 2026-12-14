// Package cables parses a cable list: one cable per line, each joining an
// A endpoint (the console server's port) to a Z endpoint (what it reaches).
package cables

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// ConsolesDir is where short-form endpoints (node/name) live.
const ConsolesDir = "/consoles"

// MaxSocketPath is the longest Unix socket path that fits in sun_path,
// leaving room for the terminating NUL.
const MaxSocketPath = 107

// Endpoint types.
const (
	Unix = "unix"
)

// Endpoint is one end of a cable, such as unix:/consoles/og1/port01.sock.
type Endpoint struct {
	Type    string
	Address string
}

func (e Endpoint) String() string {
	return e.Type + ":" + e.Address
}

// Cable joins two endpoints. Line is the cable's line number in the list.
type Cable struct {
	Line int
	A, Z Endpoint
}

func (c Cable) String() string {
	return c.A.String() + " " + c.Z.String()
}

// Parse parses a cable list. Lines end in LF or CRLF; blank lines and lines
// starting with # are ignored. Every other line has exactly two
// whitespace-separated fields, A then Z. Each field is either node/name,
// short for unix:/consoles/node/name.sock, or unix:PATH with an absolute PATH.
//
// After expansion, an endpoint may appear only once in the list and a cable
// may not join an endpoint to itself. Parse reports every error it finds, each
// with its line number, and returns no cables if there is any error.
func Parse(text string) ([]Cable, error) {
	var (
		cables []Cable
		errs   []error
		seen   = map[string]int{}
	)
	for i, line := range strings.Split(text, "\n") {
		n := i + 1
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) != 2 {
			msg := fmt.Sprintf("expected 2 fields (A Z), got %d", len(fields))
			for _, f := range fields[1:] {
				if strings.HasPrefix(f, "#") {
					msg += "; inline comments are not supported"
					break
				}
			}
			errs = append(errs, lineError(n, msg))
			continue
		}

		a, errA := ParseEndpoint(fields[0])
		if errA != nil {
			errs = append(errs, lineError(n, "A: "+errA.Error()))
		}
		z, errZ := ParseEndpoint(fields[1])
		if errZ != nil {
			errs = append(errs, lineError(n, "Z: "+errZ.Error()))
		}
		if errA != nil || errZ != nil {
			continue
		}

		if a == z {
			errs = append(errs, lineError(n, fmt.Sprintf("A and Z are the same endpoint (%s)", a)))
			continue
		}
		ok := true
		for _, e := range []Endpoint{a, z} {
			if prev, dup := seen[e.String()]; dup {
				errs = append(errs, lineError(n, fmt.Sprintf("%s is already used on line %d", e, prev)))
				ok = false
				continue
			}
			seen[e.String()] = n
		}
		if ok {
			cables = append(cables, Cable{Line: n, A: a, Z: z})
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return cables, nil
}

// ParseEndpoint parses one endpoint: node/name or unix:PATH, where PATH is
// absolute.
func ParseEndpoint(s string) (Endpoint, error) {
	e, err := parseEndpoint(s)
	if err != nil {
		return Endpoint{}, fmt.Errorf("%q: %w", s, err)
	}
	return e, nil
}

func parseEndpoint(s string) (Endpoint, error) {
	typ, addr, hasType := strings.Cut(s, ":")
	if !hasType {
		return parseShort(s)
	}
	switch typ {
	case Unix:
		return parseUnix(addr)
	case "tcp", "exec":
		return Endpoint{}, fmt.Errorf("endpoint type %q is not supported yet", typ)
	default:
		return Endpoint{}, fmt.Errorf("unknown endpoint type %q", typ)
	}
}

func parseShort(s string) (Endpoint, error) {
	node, name, ok := strings.Cut(s, "/")
	if !ok || !validSegment(node) || !validSegment(name) {
		return Endpoint{}, errors.New("expected node/name or unix:PATH")
	}
	return parseUnix(path.Join(ConsolesDir, node, name+".sock"))
}

func validSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.Contains(s, "/")
}

func parseUnix(p string) (Endpoint, error) {
	if p == "" {
		return Endpoint{}, errors.New("missing socket path")
	}
	if strings.ContainsRune(p, 0) {
		return Endpoint{}, errors.New("socket path contains a NUL byte")
	}
	// Relative paths would let two spellings name the same socket.
	if !path.IsAbs(p) {
		return Endpoint{}, errors.New("socket path must be absolute")
	}
	p = path.Clean(p)
	if len(p) > MaxSocketPath {
		return Endpoint{}, fmt.Errorf("socket path %s is %d bytes; the limit is %d", p, len(p), MaxSocketPath)
	}
	return Endpoint{Type: Unix, Address: p}, nil
}

func lineError(n int, msg string) error {
	return fmt.Errorf("line %d: %s", n, msg)
}
