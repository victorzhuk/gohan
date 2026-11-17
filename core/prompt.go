package gohan

// PromptRef names a versioned prompt the bound PromptSource resolves at run
// start. The zero value names nothing and Build refuses it.
type PromptRef struct {
	Name  string
	Label string
}
