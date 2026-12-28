// Package processseam is what stands between agentd and the processes (runs, templates, the steps
// that agents take): who asks, and the two lists of what each side has from the other. Neither
// imports the other; pkg/claude/daemon hands each its list.
//
// Nothing here decides anything. Who may do what is agentd's to say.
package processseam

import (
	"context"
	"net/http"
)

// Kind says what a caller was taken for.
type Kind int

const (
	// Nobody is everybody who is neither: not identified, not confirmed, or an agent whose
	// conversation isn't known. It is the zero value, so that what was left out is never the operator.
	Nobody Kind = iota
	Operator
	Agent
)

// Caller is who a request comes from.
type Caller struct {
	Kind Kind
	// Conv is the conversation of the calling process as it was found, which may be there for
	// Nobody too. Only for Agent is it confirmed.
	Conv string
}

type actorKey struct{}

// WithActor has what a request changes recorded as the word of actor, somebody on a linked machine.
// It gives no right. Only agentd sets it, for a request whose rights it has checked.
func WithActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

// ActorOf is the actor that was set for the request, "" for none: then nobody is named here, and
// the caller whom the check of the right returned is the one to record.
func ActorOf(r *http.Request) string {
	actor, _ := r.Context().Value(actorKey{}).(string)
	return actor
}
