//go:build !windows

package trust

type platformSrtRegistryReader struct{}

// NewPlatformSrtRegistryReader returns the platform registry contract reader.
func NewPlatformSrtRegistryReader() SrtRegistryReader { return platformSrtRegistryReader{} }

// ReadSrtContract has no machine registry on non-Windows platforms: report the
// contract as absent so callers can fall back to legacy/test-injected paths.
func (platformSrtRegistryReader) ReadSrtContract() (SrtContract, bool, error) {
	return SrtContract{}, false, nil
}
