package notify

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// eventKindConstants returns the value of every constant in this
// package whose name starts with "Event", read from the package's
// own sources.
//
// Reading the sources rather than a hand-written list means a newly
// declared event kind is covered by the test the moment it is
// written. The failure this test exists to prevent is exactly a kind
// that was declared but never registered with the renderer: render()
// then fails with "no subject template registered", and the notifier
// drops the event with a warning. That is what happened to
// EventUserPendingApproval — the admins were never told a user was
// waiting.
func eventKindConstants(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	require.NoError(t, err)

	var kinds []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		kinds = append(kinds, eventKindsInFile(t, name)...)
	}
	return kinds
}

// eventKindsInFile returns the Event* constants declared in one Go
// source file.
func eventKindsInFile(t *testing.T, name string) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, nil, 0)
	require.NoError(t, err, "parsing %s", name)

	var kinds []string
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			kinds = append(kinds, constKinds(spec)...)
		}
	}
	return kinds
}

// constKinds returns the string values of the Event* constants in one
// const declaration.
func constKinds(spec ast.Spec) []string {
	value, ok := spec.(*ast.ValueSpec)
	if !ok || len(value.Values) != len(value.Names) {
		return nil
	}
	var kinds []string
	for i, ident := range value.Names {
		if !strings.HasPrefix(ident.Name, "Event") {
			continue
		}
		lit, ok := value.Values[i].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			continue
		}
		kind, err := strconv.Unquote(lit.Value)
		if err != nil {
			continue
		}
		kinds = append(kinds, kind)
	}
	return kinds
}

// TestRenderer_HasATemplateForEveryEventKind pins that every event
// kind the package declares has a subject template and a body
// template, so the renderer can never silently drop an event.
func TestRenderer_HasATemplateForEveryEventKind(t *testing.T) {
	kinds := eventKindConstants(t)
	require.NotEmpty(t, kinds, "no event kinds found in the package sources")

	r, err := newRenderer("http://localhost:8080", nil)
	require.NoError(t, err)

	for _, kind := range kinds {
		assert.Contains(t, r.subjectTpl, kind,
			"no subject template registered for %s", kind)
		assert.Contains(t, r.bodyTpl, kind,
			"no body template registered for %s", kind)
	}
}
