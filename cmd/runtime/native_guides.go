package main

import (
	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/mcprecipe"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

// ownConnectors are the connectors of catalog as the hub tools offer them, with the connections of list. A recipe is
// left out: trigger_add makes it, the page has no form to send the person to.
func ownConnectors(catalog []connectors.Spec, list []connectors.Conn) []mcpconn.NativeOffer {
	accounts := map[string][]mcpconn.NativeAccount{}
	for _, c := range list {
		a := mcpconn.NativeAccount{ID: c.ID, Failed: c.State != connectors.StateOK}
		switch {
		case c.Next != nil:
			a.Waits = c.Next.Text.En
		case c.HubPending:
			a.Waits = "The hub has not saved it yet; the machine retries by itself"
		}
		accounts[c.Connector] = append(accounts[c.Connector], a)
	}
	var out []mcpconn.NativeOffer
	for _, sp := range catalog {
		if sp.ID == mcprecipe.ID {
			continue
		}
		o := mcpconn.NativeOffer{ID: sp.ID, Kind: string(sp.Kind), Title: sp.Title.En, TitleRu: sp.Title.Ru, Summary: sp.Summary.En,
			SummaryRu: sp.Summary.Ru, SignIn: sp.SignIn.En, Accounts: accounts[sp.ID]}
		if sp.Unavailable != nil {
			o.Unavailable = sp.Unavailable.En
		}
		for _, f := range sp.Fields {
			if f.Generate {
				continue
			}
			label := f.Label.En
			if f.Optional || f.Default != "" {
				label += " (optional)"
			}
			o.Fields = append(o.Fields, label)
		}
		out = append(out, o)
	}
	return out
}

// Only reads from the registered spec. Do not include an account name,
// connector settings, credentials, pending setup or any outward actions.
func localReadGuides(list []connectors.Conn) []mcpconn.NativeRead {
	var out []mcpconn.NativeRead
	for _, c := range list {
		if c.RemoteOnly || c.HubPending || c.Next != nil || c.State != connectors.StateOK {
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
