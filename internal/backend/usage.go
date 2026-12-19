package backend

// Load ranks the most constrained quota first. If it is equally constrained
// on both accounts, use the remaining window to break the tie.
type Load struct {
	Peak, Other float64
	Known       bool
	Unavailable bool // last local identity check failed
}

func (l Load) Exhausted() bool { return l.Unavailable || l.Known && l.Peak >= 100 }

func (l Load) PreferTo(r Load) bool {
	if l.Exhausted() != r.Exhausted() {
		return r.Exhausted()
	}
	if !l.Known || !r.Known {
		return !l.Known && r.Known && r.Peak >= 95
	}
	if l.Peak != r.Peak {
		return l.Peak < r.Peak
	}
	return l.Other < r.Other
}
