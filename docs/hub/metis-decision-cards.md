# Decision cards: what changed, current state, next owner

An event is evidence; the unit the person reads is a goal. Several sources can update one goal, and one meeting can update several independent goals. A common person or chat alone does not establish that the goals are the same.

## Run contract

1. Sorting checks the referenced item, reply target, later answers and existing case. Is this new to the decision? Do not confuse an inbox cursor with resolving a request. Missing read evidence is unknown. A duplicate or an already-read item with no new implication is not a new task.
2. Separate stages of the same decision. Store a proposed time as a window with its source; change it to a confirmed event only on evidence. Record another participant’s promise as waiting, not the owner’s deadline. Never infer a booking from a price search.
3. Humanize after verification: lead with the change, add only decision-critical context and give the next owner. Only ask the person to act when it is actually their turn. Link the exact source. A photo is useful if it identifies the exact option, not as decoration.
4. If a cheap permitted read can change the choice, define the question and stop condition first. Compare existing candidates on like-for-like terms before looking for more. A checkout, message, development run or credential request is not research. No private chat contents, identifying URLs or personal details in public queries. The user’s importance floor and route permissions still apply.
5. Publish the outcome into the same case. Multiple updates before reading count once. Unrelated cases remain separate. Do not mark the original Telegram thread read. Do not publish a second item just because a worker finished.

## Sources and choices

- [Agent Skills specification](https://agentskills.io/specification): discovery metadata says *when* to invoke a skill; keep essential steps in SKILL.md and put contrasting worked examples one link away. Applied here: one short decision protocol and examples for travel, assignments, purchases, incident recovery and payments.
- [Building effective agents](https://www.anthropic.com/engineering/building-effective-agents): use predictable workflows where possible, agents for uncertain paths, with explicit stopping conditions. Applied here: card identity, version and read accounting belong in the hub; the model judges whether new evidence changes an actual decision. Do not schedule research on every incoming message.

## Evidence, not promises

`evals/decision-ab/` is a synthetic paired comparison. Check raw results and the method before concluding that a prompt or model is better. Choice selection cannot establish correct feed persistence, time-window extraction, free-form prose quality or effective real-world research: those require different checks. No transcript or live account data should become an evaluation input.
