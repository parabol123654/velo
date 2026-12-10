//go:build race

package server

// raceEnabled is true under go test -race, which makes imports about 40 times slower.
const raceEnabled = true
