package theme

// Icons are Nerd Font glyphs, the only icon set kc uses in CLI and TUI output:
// colour emoji and generic Unicode symbols render inconsistently across fonts.
// Keep a space after each icon, since non-Mono Nerd Font variants draw glyphs
// wider than one cell. Check a new glyph exists with fc-list ":charset=XXXX".
const (
	IconPass      = "\uf00c"     // nf-fa-check: a check passed, something done
	IconFail      = "\uf00d"     // nf-fa-times: a check failed, an error
	IconNew       = "\uf10c"     // nf-fa-circle_o: challenge not started
	IconStarted   = "\uf192"     // nf-fa-dot_circle_o: the challenge in progress (the active one)
	IconAttempted = "\uf042"     // nf-fa-adjust: started before and given up (not active)
	IconLocked    = "\uf023"     // nf-fa-lock: prerequisites missing
	IconMissing   = "\uf05e"     // nf-fa-ban: needs something the cluster lacks
	IconComplete  = "\uf005"     // nf-fa-star: challenge completed
	IconCleaned   = "\U000f00e2" // nf-md-broom: cleanup verified
	IconStreak    = "\uf06d"     // nf-fa-fire: daily streak
	IconTip       = "\uf0eb"     // nf-fa-lightbulb_o: advice after a failure
	IconItem      = "\uf105"     // nf-fa-angle_right: bullets and log lines
	IconChecked   = "\uf046"     // nf-fa-check_square_o: a checked option (filters window)
	IconUnchecked = "\uf096"     // nf-fa-square_o: an unchecked option
	IconLogo      = "\U000f10fe" // nf-md-kubernetes
	IconTime      = "\uf017"     // nf-fa-clock_o: time spent on a challenge
	IconNotes     = "\uf24a"     // nf-fa-sticky_note_o: your notes on a challenge
	IconDaily     = "\uf073"     // nf-fa-calendar: today's challenge (kc daily)
)
