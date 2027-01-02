package model

import "context"

// Printed holds what a command printed, without the lines that beehest adds around it. Those lines name paths of this machine, so a text that
// can leave the machine is built from Printed and never from the output that holds them.
type Printed struct{ text string }

type printedKey struct{}

// KeepPrinted returns a context under which the run of a command fills the returned Printed. It stays empty when no command ran.
func KeepPrinted(ctx context.Context) (context.Context, *Printed) {
	kept := &Printed{}

	return context.WithValue(ctx, printedKey{}, kept), kept
}

// SetPrinted gives the Printed of ctx, if it has one, what the command printed.
func SetPrinted(ctx context.Context, text string) {
	if kept, ok := ctx.Value(printedKey{}).(*Printed); ok {
		kept.text = text
	}
}

// Text is what the command printed.
func (p *Printed) Text() string { return p.text }
