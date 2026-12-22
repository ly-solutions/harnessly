package main

import (
	"os"
	"strings"

	"github.com/ly-solutions/harnessly/internal/agentskills"
	"github.com/ly-solutions/harnessly/internal/docsreader"
	"github.com/ly-solutions/harnessly/internal/integrations"
)

// Where the documents of this machine go and are read. A document is published through the hub (`harnessly docs publish`),
// and that needs no address of the documents service on the machine: what the agents are told and where a document opens
// go by the hub's own word (docsreader.EnvReader), not by RUNTIME_ARTIFACTS_URL.

// hubReader is where the machine's hub shows its documents, as the environment has it now: the hub's word comes while the
// runtime runs (hub_links.go).
func hubReader() docsreader.Reader { return docsreader.FromEnv(os.Getenv) }

// The ways a text becomes a document here.
const (
	docsNone    = ""
	docsHub     = agentskills.DocumentsHub     // harnessly docs publish, through the hub
	docsUnknown = agentskills.DocumentsUnknown // as docsHub, but nobody said whether documents are kept: the command tells
	docsCatalog = agentskills.DocumentsCatalog // artifacts publish, straight to the documents service: a machine with no hub
)

// docsVia is how an agent of this machine publishes a document. A hub that does not say whether it keeps documents (an
// older one) is taken to keep them when the machine was given their address; with no address nobody knows, which is not
// the same as a hub that said it keeps none.
func docsVia() string {
	told := strings.TrimSpace(os.Getenv(docsreader.EnvReader))
	catalog := integrations.FromEnv(os.Getenv).ArtifactsURL != ""
	linked := hubMode() || strings.TrimSpace(os.Getenv(docsreader.EnvLinked)) != ""
	switch {
	case told != "" && told != docsreader.None:
		return docsHub
	case told == "" && (strings.TrimSpace(os.Getenv("RUNTIME_DOCS_HOST")) != "" || (linked && catalog)):
		return docsHub
	case told == "" && linked:
		return docsUnknown
	case catalog:
		return docsCatalog
	}
	return docsNone
}
