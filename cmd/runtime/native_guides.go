package main

import (
	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

// Only reads from the registered spec. Do not include an account name,
// connector settings, credentials, pending setup or any outward actions.
func localReadGuides(list []connectors.Conn) []mcpconn.NativeRead {
	var out []mcpconn.NativeRead
	for _, c := range list {
		if c.RemoteOnly || c.HubPending || c.State != connectors.StateOK {
			continue
		}
		impl, ok := connectors.Lookup(c.Connector)
		if !ok {
			continue
		}
		if _, ok := impl.(connectors.Reader); !ok {
			continue
		}
		spec := impl.Spec()
		for _, t := range spec.Tools {
			r := mcpconn.NativeRead{ID: c.ID, Connector: spec.ID, Title: spec.Title.En + " " + spec.Title.Ru, Tool: t.Name, Description: t.Summary}
			for _, arg := range t.Args {
				r.Args = append(r.Args, mcpconn.NativeArgument{Name: arg.Name, Description: arg.Summary, Required: arg.Required})
			}
			out = append(out, r)
		}
	}
	return out
}
