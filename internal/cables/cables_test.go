package cables

import (
	"reflect"
	"strings"
	"testing"
)

func unix(p string) Endpoint { return Endpoint{Type: Unix, Address: p} }

func TestParse(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []Cable
	}{
		{
			name: "short forms",
			text: "og1/port01 ceos1/console\nog1/port02 ceos2/console\n",
			want: []Cable{
				{Line: 1, A: unix("/consoles/og1/port01.sock"), Z: unix("/consoles/ceos1/console.sock")},
				{Line: 2, A: unix("/consoles/og1/port02.sock"), Z: unix("/consoles/ceos2/console.sock")},
			},
		},
		{
			name: "full forms, CRLF, comments, blanks and tabs",
			text: "# cables\r\n\r\n  # indented comment\r\n\tunix:/run/a.sock \t unix:/run/b.sock\r\n",
			want: []Cable{
				{Line: 4, A: unix("/run/a.sock"), Z: unix("/run/b.sock")},
			},
		},
		{
			name: "mixed forms, no trailing newline",
			text: "og1/port03 unix:/consoles/og2/console.sock",
			want: []Cable{
				{Line: 1, A: unix("/consoles/og1/port03.sock"), Z: unix("/consoles/og2/console.sock")},
			},
		},
		{
			name: "only comments",
			text: "# og1/port01 ceos1/console\n\n",
		},
		{
			name: "empty",
			text: "",
		},
		{
			name: "path of exactly 107 bytes",
			text: "a/b unix:/" + strings.Repeat("x", 106),
			want: []Cable{
				{Line: 1, A: unix("/consoles/a/b.sock"), Z: unix("/" + strings.Repeat("x", 106))},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.text)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Parse:\n got %v\nwant %v", got, tt.want)
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string // one entry per reported error, in order
	}{
		{
			name: "one field",
			text: "og1/port01\n",
			want: []string{"line 1: expected 2 fields (A Z), got 1"},
		},
		{
			name: "inline comment",
			text: "og1/port01 ceos1/console # rack 1\n",
			want: []string{"line 1: expected 2 fields (A Z), got 5; inline comments are not supported"},
		},
		{
			name: "bad short forms",
			text: "og1 og1/port01/x\n/port01 og1/\n./a ../b\n",
			want: []string{
				`line 1: A: "og1": expected node/name or unix:PATH`,
				`line 1: Z: "og1/port01/x": expected node/name or unix:PATH`,
				`line 2: A: "/port01": expected node/name or unix:PATH`,
				`line 2: Z: "og1/": expected node/name or unix:PATH`,
				`line 3: A: "./a": expected node/name or unix:PATH`,
				`line 3: Z: "../b": expected node/name or unix:PATH`,
			},
		},
		{
			name: "endpoint types",
			text: "og1/port01 tcp:vmx1:5000\nexec:cli og1/port02\nog1/port03 ftp:x\nunix: og1/port04\n",
			want: []string{
				`line 1: Z: "tcp:vmx1:5000": endpoint type "tcp" is not supported yet`,
				`line 2: A: "exec:cli": endpoint type "exec" is not supported yet`,
				`line 3: Z: "ftp:x": unknown endpoint type "ftp"`,
				`line 4: A: "unix:": missing socket path`,
			},
		},
		{
			name: "unusable unix paths",
			text: "unix:a.sock unix:/tmp/a.sock\nunix:/tmp/b\x00c unix:/tmp/b\n",
			want: []string{
				`line 1: A: "unix:a.sock": socket path must be absolute`,
				`line 2: A: "unix:/tmp/b\x00c": socket path contains a NUL byte`,
			},
		},
		{
			name: "path too long",
			text: "a/b unix:/" + strings.Repeat("x", 107) + "\n",
			want: []string{
				`line 1: Z: "unix:/` + strings.Repeat("x", 107) + `": socket path /` + strings.Repeat("x", 107) + ` is 108 bytes; the limit is 107`,
			},
		},
		{
			name: "short form expands past the limit",
			text: "a/b n/" + strings.Repeat("x", 91) + "\n",
			want: []string{
				`line 1: Z: "n/` + strings.Repeat("x", 91) + `": socket path /consoles/n/` + strings.Repeat("x", 91) + `.sock is 108 bytes; the limit is 107`,
			},
		},
		{
			name: "self-connection after expansion",
			text: "og1/console unix:/consoles//og1/./console.sock\n",
			want: []string{"line 1: A and Z are the same endpoint (unix:/consoles/og1/console.sock)"},
		},
		{
			name: "duplicates after expansion",
			text: "og1/port01 ceos1/console\n\nog1/port02 unix:/consoles/ceos1/console.sock\nunix:/consoles/og1/port01.sock og2/console\n",
			want: []string{
				"line 3: unix:/consoles/ceos1/console.sock is already used on line 1",
				"line 4: unix:/consoles/og1/port01.sock is already used on line 1",
			},
		},
		{
			name: "good lines are not returned when others fail",
			text: "og1/port01 ceos1/console\nog1/port02\n",
			want: []string{"line 2: expected 2 fields (A Z), got 1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.text)
			if err == nil {
				t.Fatalf("Parse succeeded with %v; want errors", got)
			}
			if got != nil {
				t.Errorf("Parse returned cables %v alongside an error", got)
			}
			if lines := strings.Split(err.Error(), "\n"); !reflect.DeepEqual(lines, tt.want) {
				t.Errorf("Parse errors:\n got %q\nwant %q", lines, tt.want)
			}
		})
	}
}
