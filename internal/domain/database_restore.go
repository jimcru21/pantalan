package domain

// DatabaseRestoreFence identifies one potentially in-flight replacement.
type DatabaseRestoreFence struct {
	Operation, Container, Generation, Before string
}
