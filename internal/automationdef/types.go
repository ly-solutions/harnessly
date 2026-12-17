// Package automationdef defines the portable routine specification. Its data
// describes a plan and scope, and never authorizes access or executes a step.
package automationdef

type Workflow struct {
	Version     int      `json:"version"`
	Execution   string   `json:"execution,omitempty"`
	Description string   `json:"description"`
	Steps       []Step   `json:"steps"`
	Format      string   `json:"format,omitempty"`
	Example     string   `json:"example,omitempty"`
	OnFailure   string   `json:"onFailure,omitempty"`
	Sources     []Source `json:"sources,omitempty"`
	Grants      []Grant  `json:"grants,omitempty"`
	Session     string   `json:"session,omitempty"`
	Listen      *Listen  `json:"listen,omitempty"`
}

type Step struct {
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

type Source struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type Grant struct {
	Connection string   `json:"connection"`
	Tools      []string `json:"tools"`
	Resources  []string `json:"resources"`
}

type Listen struct {
	Types      []string `json:"types"`
	Connection string   `json:"connection"`
	Threads    []string `json:"threads"`
}

type ModelChoice struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort,omitempty"`
}
