package agentwire

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNoticeSenderName_NobodyPassesForTheOperator(t *testing.T) {
	for _, name := range []string{"the human operator", "Human  Operator", " operator.", "The-Operator", "the human\u200b operator",
		"ＯＰＥＲＡＴＯＲ", "the human operator;", "[operator]", "the human operator" + "                              x"} {
		assert.Empty(t, NoticeSenderName(name), name)
	}
	for name, want := range map[string]string{"ann": "ann", "operator-ui": "operator-ui", "the operators": "the operators", "a;b]": "a b"} {
		assert.Equal(t, want, NoticeSenderName(name))
	}
}
