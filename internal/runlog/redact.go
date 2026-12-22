package runlog

import (
	"regexp"
	"strings"
)

const masked = "***"

var (
	// assignmentArg is a NAME=value word; the value is what may be a secret.
	assignmentArg = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_.]*)=(?s:.+)$`)
	// secretOption names an option whose value is a credential.
	secretOption = regexp.MustCompile(`(?i)token|secret|passw|passwd|pwd|credential|auth|cookie|(api|private|access)[-_.]?key`)
	urlUserInfo  = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s?#]*@`)
)

// MaskArgv returns argv with the values that look like secrets replaced, for the run log and
// the alert command: NAME=value assignments, the values of --token style options and the
// user information of URLs. Everything else stays, so a run can still be reproduced.
func MaskArgv(argv []string) []string {
	out := make([]string, len(argv))
	secretNext := false
	for i, arg := range argv {
		isOption := strings.HasPrefix(arg, "-")
		if secretNext && !isOption {
			out[i], secretNext = masked, false
			continue
		}
		secretNext = false
		if isOption {
			out[i], secretNext = maskOption(arg)
			continue
		}
		out[i] = maskValue(arg)
	}
	return out
}

// maskOption masks the value inside `--name=value`; secretNext is true when the value of a
// credential option is the following word.
func maskOption(arg string) (out string, secretNext bool) {
	name, value, hasValue := strings.Cut(arg, "=")
	switch secret := secretOption.MatchString(name); {
	case !hasValue:
		return arg, secret
	case secret || strings.Contains(name, "env."):
		return name + "=" + masked, false
	default:
		return name + "=" + maskValue(value), false
	}
}

func maskValue(value string) string {
	if m := assignmentArg.FindStringSubmatch(value); m != nil {
		return m[1] + "=" + masked
	}
	return urlUserInfo.ReplaceAllString(value, "${1}"+masked+"@")
}
