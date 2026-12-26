package version

// Version is stamped into both binaries at build time via -ldflags when
// desired; the constant is a sane fallback.
var Version = "0.2.0"
