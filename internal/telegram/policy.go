package telegram

// Allows re-checks the current routing policy for stored work. A scope is not
// itself a grant. Job replies require the same privilege as job creation.
func (p Policy) Allows(s Scope, privileged bool) bool {
	r, ok := p.Chats[s.Chat]
	if !ok || p.BotID <= 0 || p.Bot == "" || s.Bot != p.Bot || s.Sender <= 0 || s.Profile == "" || s.Workspace == "" || s.Access == "" || s.Profile != r.Profile || s.Access != r.Access || s.Workspace != r.Workspace || privileged && !r.Admins[s.Sender] {
		return false
	}
	if r.OnlyThread != 0 && (r.OnlyThread < 1 || r.Private || s.Kind != "topic" || s.Thread != r.OnlyThread) {
		return false
	}
	if r.Private {
		return s.Kind == "dm" && s.Thread == 0 && s.Sender == s.Chat && r.Users[s.Sender]
	}
	return s.Chat < 0 && (r.Users[s.Sender] || r.Members) && (s.Kind == "topic" && s.Thread > 0 || s.Kind == "sender" && s.Thread == 0)
}
