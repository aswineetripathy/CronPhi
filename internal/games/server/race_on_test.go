//go:build race

package server

// raceDetector: the test binary runs under -race, which makes Go code many times slower.
const raceDetector = true
