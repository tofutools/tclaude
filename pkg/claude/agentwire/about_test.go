package agentwire

import (
	"github.com/stretchr/testify/assert"
	"testing"
)

// Nobody but the operator is read as "(operator)", whatever the operator is called, and in
// whichever brackets it stands. A word in the name is no bracket.
func TestPassesForOperator(t *testing.T) {
	for _, name := range []string{"operator", "The Operator", "Kari (operator)", "x [operator]", "x {Operator}", "x （operator）", "x <operator>", "x «operator»",
		"x (the human operator)", "x (human-operator)", "x (oper\u200bator)", "x (oper\u3164ator)", "x ( operator", "(operator) x", "Operator (Kari)", "Kari (operator - away)", "Kari (your operator)", "Kari [the operator, back soon]", "x 【operator】", `x "operator"`} {
		assert.True(t, PassesForOperator(name), name)
		assert.Empty(t, NoticeSenderName(name), name)
	}
	for _, name := range []string{"k8s-operator", "The operator's name is cached", "the operator’s name", "the k8s operator (go)", "docs (operators and more)", "operator tests", "operators", "ann (operators)", "ann (worker)", "ann", ""} {
		assert.False(t, PassesForOperator(name), name)
	}
}
