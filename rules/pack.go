// Package rulepack ships the support coaching rules with the app, so they work from the first
// start. The same file on the main branch is where an installed app looks for newer ones.
package rulepack

import _ "embed"

//go:embed lich-hard-support.json
var Shipped []byte

// URL is the newest version of the file.
const URL = "https://raw.githubusercontent.com/dani-rodr/gourdian/main/rules/lich-hard-support.json"
