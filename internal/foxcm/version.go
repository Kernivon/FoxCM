package foxcm

// Version is the FoxCM release version. Release builds override it through
// -ldflags "-X foxcm/internal/foxcm.Version=..."; the value here keeps
// `go run ./cmd/foxcm` in sync with
// the VERSION file for source checkouts.
var Version = "3.4.2"
