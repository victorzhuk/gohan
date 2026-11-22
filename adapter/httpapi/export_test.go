package httpapi

// SetEntropySource swaps the package entropy source and returns a restore for
// the previous one.
func SetEntropySource(read func([]byte) (int, error)) (restore func()) {
	prev := entropySource
	entropySource = read
	return func() { entropySource = prev }
}
