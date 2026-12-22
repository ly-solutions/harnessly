# What each agent CLI can do

harnessly runs three agent CLIs: Claude Code, Codex and Antigravity. They speak to the chat in different ways, so
the same button may take a different road, and a few things one CLI can do another cannot. This page says which.

## How the chat hears an agent

| | Claude Code | Codex | Codex with its app-server | Antigravity |
| --- | --- | --- | --- | --- |
| Turned on by | always | always | `RUNTIME_CODEX_APPSERVER=1`, Codex 0.147 or newer | `RUNTIME_ANTIGRAVITY_NATIVE=on` |
| Messages go in | typed in its terminal | typed in its terminal | JSON-RPC to the server | the Agent Client Protocol, through a bridge |
| The end of a turn | hooks and the transcript | hooks and the transcript | the server | the bridge |

## Questions with options

| | Claude Code | Codex | Codex with its app-server | Antigravity |
| --- | --- | --- | --- | --- |
| The card appears in the chat | yes | yes | yes | yes |
| One option | yes | yes | yes | yes |
| Several options | yes | no: its question tool has no such kind | no, the same | yes |
| Own words | yes, except beside previews | yes | yes | yes |
| A question with no options | no: its dialog has none | yes | yes | yes |

Codex's dialog is not Claude's: a digit picks an option and at once goes to the next question or sends the answers, and
own words are a note to its row «None of the above». The runtime therefore reads that dialog before every key
(`internal/screen/codex_question.go`, `internal/typist/codex_question.go`). When the question on the screen is not the
one on the card, or somebody is writing in its field, no key goes in: the card opens again and says to answer in the
terminal. «Chat about it» is Codex's Esc, which stops the turn, because Codex has no other way to leave a question.
