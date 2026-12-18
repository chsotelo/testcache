package fingerprint

import "strings"

// rawDepMark ends a dependency that is hashed byte for byte. A type test depends on what tsc
// reads, which includes comments (// @ts-expect-error, /// <reference>) and the type-only
// statements that normalization drops.
const rawDepMark = "\x00raw"

// JoinRawDep marks a dependency to be hashed byte for byte.
func JoinRawDep(path string) string {
	return path + rawDepMark
}

// SplitRawDep returns the file behind a dependency and whether it is hashed byte for byte.
func SplitRawDep(dep string) (path string, raw bool) {
	return strings.CutSuffix(dep, rawDepMark)
}
