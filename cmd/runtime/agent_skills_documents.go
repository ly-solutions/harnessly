package main

// documentsPromptText is the one rule on documents, the same for every agent: what a person is to read is a published
// document with an address, and a .md is only its source. It is given wherever this machine can publish, by the way it
// does (docsVia), and to nobody else: an install without documents is not told to publish.
func documentsPromptText(via string) string {
	publish := "`harnessly docs publish report.md --title \"…\"` (`--slug <slug>` for a new version of the same document)"
	switch via {
	case docsNone:
		return ""
	case docsCatalog:
		publish = "`artifacts publish --file report.md --title \"…\"` (with the slug it printed, for a new version of the same document)"
	}
	return "## Documents\n\n" +
		"What you write for the person to read (a report, a summary, an analysis, a plan, a specification, a team handoff; «итоги», «разбор», " +
		"«план», «для команды», «дай ссылку») is a document, not a file. Do it in this order, without being asked for a link:\n\n" +
		"1. Write the text to a .md or .html file. That file is only the source.\n" +
		"2. Publish it: " + publish + ". A document is private until the person shares it.\n" +
		"3. Run `harnessly open` with the address it printed, and give that address in your answer.\n\n" +
		"Never finish with the path of a .md or by opening the local file: the person cannot share it, comment on it or find it in Documents. " +
		"These stay files: files of a repository (a README, its docs, a changelog), notes and drafts for yourself, a file another program or agent reads, " +
		"what the person asked to have as a file or to keep local. A brief answer stays in the chat. " +
		"A team skill or instruction that names its own publishing command wins over step 2. " +
		"If publishing fails, say so plainly and put the text in your answer; never invent a link. " +
		"Never publish secrets, and never widen who sees a document without the person's word.\n\n"
}
