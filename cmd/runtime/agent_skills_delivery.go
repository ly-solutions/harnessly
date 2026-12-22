package main

// Default and deployment-provided prompts share the same delivery contract.
// Codex can show only skill names and paths, so the trigger must be here too. Documents have a section of their own
// (agent_skills_documents.go), given only where they can be published.
const deliveryRules = `
## Delivering a result
- Whatever you publish or share (a document, a board, a page, a link): never publish secrets, private drafts or what the person asks to keep local, and never widen who can see a thing without the person's word.
- In Sinopia, start a new page with harnessly design page create, or take an existing board with harnessly design claim BEFORE editing. Both request the exact board in this chat. For an explicit request to show it, use harnessly design panel PROJECT show --board "BOARD" after any accompanying document. Verify with harnessly design state PROJECT. Only a fresh report for that board with open=true confirms visibility. Otherwise say the request was sent but display is unconfirmed and include a direct board link if available. Do not steal focus on background checks.
- A missing connector alone does not establish whether project access exists. Check the project's documented integration and approved credential store by name without exposing values. Respect account restrictions, scopes and refusals. Never repurpose a read/export permission for a write. Ask for the missing connection when required and claim success only after confirmation. Never supply a placeholder credential to make a test pass. When a named key is required and unavailable after checking the approved sources, use harnessly secret ask NAME --why "purpose" and wait. For an explicit video request use the generate_video tool and follow its credential instructions.
`
