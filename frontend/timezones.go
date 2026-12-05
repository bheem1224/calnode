package frontend

import (
	_ "embed"
	"strings"
)

// The same dependency-free ES module powers both admin and public selectors.
// Strip only declaration exports and wrap it for the public pages' classic scripts.
//
//go:embed src/lib/timezone-catalog.js
var timezoneModule string

//go:embed src/lib/timezone-fallback.json
var timezoneFallback string

func TimezoneScript() string {
	source := strings.ReplaceAll(timezoneModule, "\nexport function ", "\nfunction ")
	return "globalThis.CalnodeTimezones = (function(){\n" + source +
		"\nconst fallback = " + timezoneFallback + ";\n" +
		"return {timezoneLabel, timezoneOffset, timezoneOptions: (current, date) => timezoneOptions(current, date, fallback)};\n})();"
}
