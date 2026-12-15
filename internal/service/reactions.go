package service

import (
	_ "embed"
	"strings"
)

// Exact fully-qualified sequences from Unicode Emoji 17.0, including
// modifiers, flags and joined emoji. See UNICODE-LICENSE.txt.
//
//go:embed emoji.txt
var emojiData string

var allowedReactions = func() map[string]bool {
	allowed := make(map[string]bool)
	for _, item := range strings.Fields(emojiData) {
		allowed[item] = true
	}
	return allowed
}()
