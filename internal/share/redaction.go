package share

import "github.com/ly-solutions/harnessly/internal/share/redact"

// Keep the snapshot API while the hub can use the same redaction rules without the runtime.
type Redactor = redact.Redactor
type RedactorConfig = redact.RedactorConfig

func NewRedactor(c RedactorConfig) *Redactor { return redact.NewRedactor(c) }

func EnvSecrets(environ []string, authVar string) []string {
	return redact.EnvSecrets(environ, authVar)
}
