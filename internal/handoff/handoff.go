// Package handoff carries a conversation's context to another one: a fork's own copy of a Claude session cut after a
// turn, an excerpt of a transcript within a budget, the note an agent writes for the next one, and the blocks these go
// in as a first message (a handoff) or as a message back into the conversation a fork came from (a merge).
package handoff

import (
	"strings"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// DefaultBudget is how many tokens an excerpt takes at most unless the target's window is smaller.
const DefaultBudget = 16_000

// Tokens is the size of a text as the runtime estimates it: about four characters a token.
func Tokens(s string) int { return (utf8.RuneCountInString(s) + 3) / 4 }

// Window is the context window of a model, in tokens, as far as the runtime knows it.
func Window(provider wire.Provider, model string) int {
	switch {
	case provider == wire.ProviderClaude && strings.HasSuffix(model, "[1m]"):
		return 1_000_000
	case provider == wire.ProviderClaude:
		return 200_000
	}
	return 272_000
}

// Budget is the tokens an excerpt for the model may take: DefaultBudget, and never more than a quarter of its window.
func Budget(provider wire.Provider, model string) int {
	return BudgetIn(Window(provider, model))
}

// BudgetIn is Budget for a model whose window is known: the vendors' models on a backend profile have their own.
func BudgetIn(window int) int {
	return min(DefaultBudget, window/4)
}

// Agent is how the blocks name an agent.
func Agent(p wire.Provider) string {
	switch p {
	case wire.ProviderCodex:
		return "Codex"
	case wire.ProviderAntigravity:
		return "Antigravity"
	}
	return "Claude"
}

// From is the conversation a block comes from.
type From struct {
	ID, Title string
	Provider  wire.Provider
	Model     string
	// Cut: the last turn there was cut short (its agent ran out of its limit, failed or was stopped for this one), so
	// the work goes on at once instead of waiting for the person's word.
	Cut bool
}

func (f From) who() string {
	who := Agent(f.Provider)
	if f.Model != "" {
		who += " (" + f.Model + ")"
	}
	return who
}

// then is what the agent does once it has read the context.
func (f From) then() string {
	if f.Cut {
		return "The last turn there was cut short before it was done: go on with the work from where it stopped, without " +
			"asking whether to. Check the state of the files first; do not redo what is done."
	}
	return "Say in a sentence or two what you took over, and wait for the person's next message; do not redo what is done."
}

// The blocks' tags. The page knows them too (web/app/next/features/chat/handoff.ts): a message that is one of them is
// drawn as a card, not as its markup.
const (
	tagHandoff = "handoff"
	tagResult  = "fork-result"
)

var attrEscaper = strings.NewReplacer(`&`, "&amp;", `"`, "&quot;", `<`, "&lt;", `>`, "&gt;", "\n", " ", "\r", " ")

func attr(k, v string) string { return " " + k + `="` + attrEscaper.Replace(v) + `"` }

// keepInside breaks a closing tag of the block in the text, so the text cannot end the block early.
func keepInside(text, tag string) string {
	return strings.ReplaceAll(text, "</"+tag, `<\/`+tag)
}

func block(tag, attrs, instructions, text string) string {
	return "<" + tag + attrs + ">\n<instructions>" + instructions + "</instructions>\n\n" +
		strings.TrimSpace(keepInside(text, tag)) + "\n</" + tag + ">"
}

// Handoff is the first message of a conversation that takes over another one's context: the text (an excerpt or a
// note) in a block that says where it comes from and what the agent is to do with it. fork marks the excerpt a fork
// starts with where the agent could not fork its session.
func Handoff(from From, mode wire.HandoffMode, fork bool, text string) string {
	attrs := attr("from", from.ID) + attr("title", from.Title) + attr("agent", string(from.Provider)) +
		attr("model", from.Model) + attr("mode", string(mode))
	what := "a note the agent there wrote for you"
	if mode == wire.HandoffExcerpt {
		what = "an excerpt of its transcript: the person's first request, the latest turns and the results of key commands"
	}
	who := from.who()
	lead := "This conversation continues the work of another one, where " + who + " worked"
	if fork {
		attrs += attr("kind", "fork")
		lead = "This conversation is a branch of another one, where " + who + " worked"
	}
	instructions := lead + ". Below is its context: " + what + ". The folder is the same. Read it. " + from.then()
	return block(tagHandoff, attrs, instructions, text)
}

// Link is the first message of a conversation that gets a reference to the previous one instead of its context: the
// agent reads that conversation itself, whole.
func Link(from From) string {
	attrs := attr("from", from.ID) + attr("title", from.Title) + attr("agent", string(from.Provider)) +
		attr("model", from.Model) + attr("mode", string(wire.HandoffLink))
	instructions := "This conversation continues the work of another one, where " + from.who() + " worked. The folder is " +
		"the same. Nothing of it was copied here: " + readItWhole(from.ID, "") + " " + from.then()
	ref := "Previous conversation: " + from.ID
	if from.Title != "" {
		ref += " (" + from.Title + ")"
	}
	return block(tagHandoff, attrs, instructions, ref)
}

// readItWhole is how an agent reads a conversation of this machine from its end back to its start, or back to the turn
// it knows already.
func readItWhole(id, since string) string {
	how := "read it yourself before anything else, all of it, with harnessly's read_conversation tool: id \"" + id + "\", limit 200"
	end := "the start of the chat"
	if since != "" {
		how += ", since \"" + since + "\" (what came before that you have already)"
		end = "everything after it"
	}
	return how + ". A call gives the newest part and, while there is more, an `older` cursor: pass it as `before` in the " +
		"next call, the rest the same, until an answer says it is " + end + "."
}

// Takeover is the first message to an agent that takes a chat over from another one inside the same chat.
type Takeover struct {
	// From is the chat and the agent that worked in it last.
	From From
	// Mode is link (the agent reads the chat itself) or history (it reads the file).
	Mode wire.HandoffMode
	// File is the chat's history in a private file, "" when there is none.
	File string
	// Since is the newest turn the agent has seen: it worked in this chat before and comes back to its own session. ""
	// for an agent new to the chat.
	Since string
	// Returns: the agent comes back, so File holds only what it was not there for.
	Returns bool
	// Partial: an earlier part of the chat is gone from the disk.
	Partial bool
}

// Text is the message.
func (t Takeover) Text() string {
	attrs := attr("from", t.From.ID) + attr("agent", string(t.From.Provider)) + attr("model", t.From.Model) +
		attr("mode", string(t.Mode)) + attr("kind", "switch")
	lead := "You take this chat over from " + t.From.who() + ". It is the same chat, person and folder. "
	what := "The chat so far"
	if t.Returns {
		lead = "You are back in this chat: after your last turn here " + t.From.who() + " worked in it. "
		what = "What was said and done since your last turn"
	}
	var how, body string
	if t.Mode == wire.HandoffLink {
		how = what + " is not copied here: " + readItWhole(t.From.ID, t.Since)
		if t.File != "" {
			how += " Without that tool read the private file named below in bounded parts, to its end."
		}
		body = "This chat: " + t.From.ID
		if t.File != "" {
			body = fileLine + t.File + "\n" + body
		}
	} else {
		how = what + " is in the private file named below, as JSONL: messages, tool calls and their results, in order. " +
			"Read all of it before anything else, in bounded parts."
		body = fileLine + t.File
	}
	if t.Partial {
		how += " An earlier part of the chat is no longer on this machine; the person can say what it held."
	}
	return block(tagHandoff, attrs, lead+how+" "+t.From.then(), body)
}

// IsTakeover: the text is the message that handed a chat to its next agent. It is a word of the runtime to that agent
// alone: another one that reads the history would take its instructions for its own.
func IsTakeover(text string) bool {
	head, _, ok := strings.Cut(strings.TrimSpace(text), ">")
	return ok && strings.HasPrefix(head, "<"+tagHandoff+" ") && strings.Contains(head, attr("kind", "switch"))
}

// fileLine opens the body of a message whose context is in a file. The page knows it too (handoff.ts).
const fileLine = "Private context file: "

// Bootstrap is a short first prompt whose approved context is in a private runtime-owned file. The CLI receives the
// path as prompt text, never as an argv substitution; the agent reads large files in bounded pieces.
func Bootstrap(from From, mode wire.HandoffMode, fork bool, path string) string {
	attrs := attr("mode", string(mode))
	lead := "Continue the work using the approved context"
	if fork {
		attrs += attr("kind", "fork")
		lead = "Continue this branch using the approved context"
	}
	what := "the approved handoff context"
	if mode == wire.HandoffHistory {
		what = "the complete JSONL transcript"
	}
	instructions := lead + ". " + what + " is in the private file named below. Read the file in bounded parts, to its " +
		"end, and take over the work. " + from.then()
	return block(tagHandoff, attrs, instructions, fileLine+path)
}

// Result is the message a fork sends back into the conversation it came from: the result note in a block that says
// which branch it is.
func Result(fork From, text string) string {
	attrs := attr("from", fork.ID) + attr("title", fork.Title) + attr("agent", string(fork.Provider))
	instructions := "This is the result of a branch of this conversation, done in a separate chat. Take it into " +
		"account from now on: say in a sentence or two what it changes for the work here, and wait for the person."
	return block(tagResult, attrs, instructions, text)
}

// NotePrompt is what the source agent is asked to write the handoff note with.
const NotePrompt = "Write a handoff note for another agent that will continue this work in a new conversation. " +
	"It has no access to this conversation: only to the same folder. Use exactly these Markdown sections: " +
	"## Goal, ## Decisions, ## Current state, ## Next steps, ## Files, ## Verify, ## Gotchas. " +
	"Be concrete: paths, commands, ids, what passed and what failed. Leave out what does not matter for the next steps. " +
	"No preamble and no closing words. Write in the language the person writes in."

// ResultPrompt is what a fork's agent is asked to write the note it sends back with.
const ResultPrompt = "This chat is a branch of another conversation. Write a short result note for that conversation: " +
	"what was done here, the files touched, the decisions made and what is left. Markdown, at most about 25 lines. " +
	"No preamble and no closing words. Write in the language the person writes in."

// PromptOf is the prompt that writes the draft of a mode that needs the agent; "" for an excerpt.
func PromptOf(mode wire.DraftMode) string {
	switch mode {
	case wire.DraftNote:
		return NotePrompt
	case wire.DraftResult:
		return ResultPrompt
	}
	return ""
}
