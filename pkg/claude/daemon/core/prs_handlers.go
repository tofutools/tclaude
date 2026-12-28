package core

// UnrecognisedPRURLMessage is the refusal of a URL presented without a
// summary that names no pull or merge request the daemon can read.
const UnrecognisedPRURLMessage = "PR URL is not a recognised pull or merge request link; " +
	"expected https://github.com/<owner>/<repo>/pull/<number> " +
	"or https://<gitlab host>/<group>/<project>/-/merge_requests/<number>. " +
	"A PR elsewhere (another forge, GitHub Enterprise, or GitLab over http) can still be presented " +
	"with --summary to give it a label; pass the same --summary again when changing its --state"
