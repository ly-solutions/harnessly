package hubproto

// DotWorkerRules is the rule set in effect for the caller at query time.
// It describes the worker prompt and eligibility for a separate work chat.
// It is neither evidence that a task started nor authorization to perform one.
type DotWorkerRules struct {
	CodeWork  bool `json:"codeWork"`
	Promises  bool `json:"promises"`
	Incidents bool `json:"incidents"`
}
