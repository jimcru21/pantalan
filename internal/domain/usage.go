package domain

// UsageRangeName names a range the Usage (see GLOSSARY.md) is answered
// over, as GET …/usage takes it in ?range=. tygo generates these for the
// SPA, so it never copies them by hand.
type UsageRangeName string

const (
	UsageHour UsageRangeName = "1h"  // in groups of a minute
	UsageDay  UsageRangeName = "24h" // in groups of 5 minutes
	UsageWeek UsageRangeName = "7d"  // in groups of 30 minutes
)
