// Package rulepack ships the support coaching rules with the app, so they work from the first
// start. The same file on the main branch is where an installed app looks for newer ones.
package rulepack

import _ "embed"

//go:embed lich-hard-support.json
var Shipped []byte

// Guide is how the AI coach should coach, sent along with its live questions.
//
//go:embed COACHING.md
var Guide []byte

// GuideURL is the newest version of Guide.
const GuideURL = "https://raw.githubusercontent.com/dani-rodr/gourdian/main/rules/COACHING.md"

// URL is the newest version of the file.
const URL = "https://raw.githubusercontent.com/dani-rodr/gourdian/main/rules/lich-hard-support.json"
