package accountsetup

import (
	"bytes"
	"slices"
	"strings"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/jsonedit"
)

const apiKeyHelper = "apiKeyHelper"

// credentialVars are the variables in the env of a settings file that sign a
// session in, and providerSwitches those that send it to a provider with a
// sign-in of its own.
var (
	credentialVars   = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}
	providerSwitches = []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"}
)

// SharedCredentials returns what in settings, a Claude Code settings file, signs
// a session in whatever account it runs on: names of variables in its env, and
// apiKeyHelper. It returns none of their values. A file that is not JSON has
// none.
func SharedCredentials(settings []byte) []string {
	body := bytes.TrimPrefix(settings, []byte(jsonedit.UTF8BOM))
	if !gjson.ValidBytes(body) {
		return nil
	}
	root := gjson.ParseBytes(body)
	env := lastMember(root, "env")
	var found []string
	for _, name := range credentialVars {
		if isSetTo(lastMember(env, name)) {
			found = append(found, name)
		}
	}
	for _, name := range providerSwitches {
		value := lastMember(env, name)
		if isSetTo(value) && !slices.Contains([]string{"0", "false", "no", "off"}, strings.ToLower(value.String())) {
			found = append(found, name)
		}
	}
	if isSetTo(lastMember(root, apiKeyHelper)) {
		found = append(found, apiKeyHelper)
	}
	return found
}

// lastMember returns the value of key in object. Of two, it is the last one, as
// for Claude Code.
func lastMember(object gjson.Result, key string) gjson.Result {
	var found gjson.Result
	if object.IsObject() {
		object.ForEach(func(k, value gjson.Result) bool {
			if k.Str == key {
				found = value
			}
			return true
		})
	}
	return found
}

func isSetTo(value gjson.Result) bool { return value.String() != "" }

// SharedCredentialsWarning says what the credentials do that SharedCredentials
// found in the settings file path, or returns "" for none.
func SharedCredentialsWarning(path string, credentials []string) string {
	if len(credentials) == 0 {
		return ""
	}
	last := len(credentials) - 1
	named := credentials[last]
	if last > 0 {
		named = strings.Join(credentials[:last], ", ") + " and " + named
	}
	return path + " sets " + named + ". Every account that gets these settings uses that, and no sign-in of its own. " +
		"To keep the accounts apart, give it to one account only."
}
