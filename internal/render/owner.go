package render

import (
	"strconv"
	"strings"

	"github.com/hafio/go-deploy-utility/containerart/workload"
)

// The ownership values every artifact carries (decided 2026-11-14): the shared module
// writes them, with the instance, as its five ownership labels on every sink, and on
// Kubernetes adds the tool's version as an annotation.
const (
	ToolName         = "solace-util"
	OwnerSolution    = "accelerator"
	OwnerDevelopedBy = "apac-psg"
)

// Owner is the identity of one deployed instance: instance is the platform's name key
// (docker.name, podman.name or kubernetes.name), and version the tool's own version, which
// the module reads on Kubernetes only, as the deploy.solace.com/version annotation. Pass ""
// for docker and podman, and on Kubernetes to leave the annotation out. A version the label
// grammar cannot carry (more than 63 characters, or a character outside letters, digits,
// '-', '_' and '.') is cleaned to one it can, since the annotation is information only.
func Owner(instance, version string) workload.Identity {
	return workload.Identity{
		Tool:        ToolName,
		Instance:    instance,
		Solution:    OwnerSolution,
		DevelopedBy: OwnerDevelopedBy,
		Version:     labelValue(version),
	}
}

// labelValue cleans s to a Kubernetes label value: each character outside letters, digits,
// '-', '_' and '.' becomes '-', the length is cut to 63, and the ends are trimmed to a
// letter or digit. A text with no letter or digit is the empty string.
func labelValue(s string) string {
	b := []byte(strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}
		return '-'
	}, s))
	if len(b) > 63 {
		b = b[:63]
	}
	alnum := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' }
	for len(b) > 0 && !alnum(b[0]) {
		b = b[1:]
	}
	for len(b) > 0 && !alnum(b[len(b)-1]) {
		b = b[:len(b)-1]
	}
	return string(b)
}

// Problems turns what a shared renderer refused into one error: a line that names the
// artifact and counts the problems, then one indented line per problem, in the module's
// order. A nil err stays nil. No line holds a value the module keeps out of its messages
// (a secret, a registry login, free text), so the list is safe to print and log.
func Problems(artifact string, err error) error {
	if err == nil {
		return nil
	}
	lines := flatten(err)
	noun := "problems"
	if len(lines) == 1 {
		noun = "problem"
	}
	out := make([]string, 0, len(lines)+1)
	out = append(out, "the "+artifact+" cannot be written: the shared module found "+strconv.Itoa(len(lines))+" "+noun+
		"; fix each one in the env file (docs/configuration.md lists every key):")
	for _, e := range lines {
		out = append(out, "  "+e.Error())
	}
	return &problemsError{msg: strings.Join(out, "\n"), cause: err}
}

// problemsError is the list Problems prints, with the module's own error kept as its
// cause so errors.As still reaches the *workload.FieldError.
type problemsError struct {
	msg   string
	cause error
}

func (e *problemsError) Error() string { return e.msg }
func (e *problemsError) Unwrap() error { return e.cause }

// flatten returns the errors an errors.Join holds, looking inside nested joins, or the
// error itself when it is not one.
func flatten(err error) []error {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		var out []error
		for _, e := range j.Unwrap() {
			out = append(out, flatten(e)...)
		}
		return out
	}
	return []error{err}
}
