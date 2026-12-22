package main

// documentsPromptText is the one rule on documents, the same for every agent: what a person is to read is a published
// document with an address, and a .md is only its source. It is given wherever this machine can publish, by the way it
// does (docsVia), and to nobody else: an install without documents is not told to publish. A hub that did not say is not
// one without documents: there the rule stands, and the command's own word is the last. What is true of who reads a
// document differs by the way: the hub's is private at first, the catalog's is open to everyone who signs in to it. What
// must never be published is in deliveryRules, which every agent gets.
func documentsPromptText(via string) string {
	private, unsure := "A document is private until the person shares it.", ""
	publish := "`harnessly docs publish report.md --title \"…\"` (`--slug <slug>` for a new version of the same document)"
	switch via {
	case docsNone:
		return ""
	case docsUnknown:
		unsure = "Nobody said yet whether documents are kept here: the command tells. If it says that there is no hub or that documents are not set up, put the text in your answer. "
	case docsCatalog:
		private = "Everyone who can sign in to the catalog can find and read it, and its old versions stay: it is not private, and do not call it so. " +
			"Ask the person before you publish what concerns people, money, an incident, a customer or anything else not meant for all of them."
		publish = "`artifacts publish --file report.md --title \"…\"` (with the slug it printed, for a new version of the same document)"
	}
	return "## Documents\n\n" +
		"What you write for the person to read (a report, a summary, an analysis, a plan, a specification, a team handoff; «итоги», «разбор», " +
		"«план», «для команды», «дай ссылку») is a document, not a file. Do it in this order, without being asked for a link:\n\n" +
		"1. Write the text to a .md or .html file. That file is only the source.\n" +
		"2. Publish it: " + publish + ". " + private + "\n" +
		"3. Run `harnessly open` with the address it printed, and give that address in your answer.\n\n" +
		"Never finish with the path of a .md or by opening the local file: the person cannot share it, comment on it or find it in Documents. " +
		"These stay files: files of a repository (a README, its docs, a changelog), notes and drafts for yourself, a file another program or agent reads, " +
		"what the person asked to have as a file or to keep local. A brief answer stays in the chat. " +
		"A team skill or instruction that names its own publishing command wins over step 2. " +
		unsure + "If publishing fails, say so plainly and put the text in your answer; never invent a link.\n\n"
}
