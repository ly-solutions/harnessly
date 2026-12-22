// Package installation is the installation document (docs/hub/installation.md): one YAML file in which whoever runs a
// hub declares what the installation does by default, kept in git next to the rest of the deployment. The package reads
// the text, checks all of it, says every problem at once with its place, and answers what a value is and where it came
// from. It knows nothing of the hub's database or API.
//
// Each section of the document is one file of this package: a field table, from which the parser, the checks and the
// JSON Schema are made, and what the section compiles to. A new section is a file and a line in `sections`.
package installation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const (
	// SchemaVersion is the only version of the document there is.
	SchemaVersion = 1
	// MaxBytes is the largest document.
	MaxBytes = 256 << 10

	// Codes of the problems (docs/hub/doctor.md).
	CodeField   = "HUB-C010" // a field that cannot be used
	CodeSecret  = "HUB-C011" // a key where only the name of one belongs
	CodeWarning = "HUB-C012" // the document is valid, and something else keeps it from working as written
)

// Modes of a setting and to whom a machine's default applies.
const (
	ModeDefault = "default"
	ModeLocked  = "locked"
)

// Document is a valid document.
type Document struct {
	SchemaVersion int             `json:"schemaVersion"`
	Machines      Machines        `json:"machines,omitzero"`
	Features      map[string]Flag `json:"features,omitempty"`
	// Switches are the rollout switches when no row of the hub speaks.
	Switches map[string]bool `json:"switches,omitempty"`
	// Providers are the model providers every machine has, ProviderPresets what is said of the templates of the «add a
	// provider» form.
	Providers       []Provider `json:"providers,omitempty"`
	ProviderPresets []Preset   `json:"providerPresets,omitempty"`

	// Source is the name of the file (or the variable) the text came from, for messages.
	Source string `json:"-"`
	lines  map[string]int
}

// Setting is a value with who may change it. The document's short form is the value alone.
type Setting struct {
	Value string `json:"value"`
	Mode  string `json:"mode,omitempty"`
	// ApplyTo says which machines take it: hubproto.ApplyNew or ApplyAll.
	ApplyTo string `json:"applyTo,omitempty"`
	// Approve is for messages: do those of other people wait for the machine's owner.
	Approve string `json:"approve,omitempty"`
}

// Locked says a lower level may not change the value.
func (s Setting) Locked() bool { return s.Mode == ModeLocked }

// Text is what a person reads, in the two languages of the product. The document's short form is one string for both.
type Text = hubproto.Text

// Hash is the hash of what the document says: the order of its keys, the comments and the short forms do not matter.
// "" for no document.
func (d *Document) Hash() string {
	if d == nil {
		return ""
	}
	raw, _ := json.Marshal(d)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ShortHash is the first characters of Hash, for people.
func (d *Document) ShortHash() string {
	if h := d.Hash(); h != "" {
		return h[:8]
	}
	return ""
}

// Line is the line a path of the document is on; 0 when the document does not name it.
func (d *Document) Line(path string) int {
	if d == nil {
		return 0
	}
	return d.lines[path]
}

// Problem is one thing wrong with the document, with its place and what to write instead. Message never holds a value
// that looks like a key.
type Problem struct {
	Code    string `json:"code"`
	Source  string `json:"source,omitempty"`
	Line    int    `json:"line,omitempty"`
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
	// Warning: the document is used all the same.
	Warning bool `json:"warning,omitempty"`
}

// Text is the problem in one line: "installation.yaml:31: machines.safe: ...".
func (p Problem) Text() string {
	var b strings.Builder
	if p.Source != "" {
		b.WriteString(p.Source)
		if p.Line > 0 {
			fmt.Fprintf(&b, ":%d", p.Line)
		}
		b.WriteString(": ")
	}
	if p.Path != "" {
		b.WriteString(p.Path + ": ")
	}
	b.WriteString(p.Message)
	return b.String()
}

// Errors are the problems that stop the hub, Warnings the others.
func Errors(ps []Problem) []Problem   { return pick(ps, false) }
func Warnings(ps []Problem) []Problem { return pick(ps, true) }

func pick(ps []Problem, warning bool) []Problem {
	var out []Problem
	for _, p := range ps {
		if p.Warning == warning {
			out = append(out, p)
		}
	}
	return out
}

// section is one top-level key of the document.
type section struct {
	name  string
	field *field
	// load takes the section's normalized value (see parser.walk) into the document and checks what the table cannot
	// say. It is called only when the table had nothing against the section.
	load func(p *parser, value any, d *Document)
	// warn says what of the section will not work with this hub. nil: nothing to say.
	warn func(d *Document, h Hub) []Problem
	// explain answers for the section's keys. nil: the section has no values yet.
	explain func(d *Document, h Hub) []Entry
}

// sections are the document's sections in the order they are shown.
var sections = []section{machinesSection, featuresSection, switchesSection,
	providersSection, presetsSection, later("checks")}

// later is a section whose name is taken and whose content this version does not read: a document written for a newer
// hub is refused with a clear word instead of being half used.
func later(name string) section {
	return section{name: name, field: &field{kind: kindLater, doc: "Not supported by this version of the hub yet."}}
}

// decode puts a normalized value into a typed one.
func decode(value, into any) {
	raw, err := json.Marshal(value)
	if err == nil {
		err = json.Unmarshal(raw, into)
	}
	if err != nil {
		panic("installation: the field table and the type differ: " + err.Error()) // caught by the package's tests
	}
}
