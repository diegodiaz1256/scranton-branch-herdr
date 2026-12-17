package anon

// Entity is one sensitive span found in a text. Value is the text itself:
// show it to the human who owns the text, never write it to a log.
type Entity struct {
	Type       string // email, person, customer...
	Start, End int    // byte offsets in the scanned text
	Value      string
	Canon      string // the dictionary term it stands for ("" : the value itself)
	Rule       string // what found it: a built-in detector, a regex, the dictionary, the internal domains
}

// Scan lists what the engine detects, whatever the actions say about it
// (an entity set to allow is not detected at all: it is switched off).
func (e *Engine) Scan(text string) []Entity {
	var out []Entity
	for _, m := range e.detect(text) {
		out = append(out, Entity{Type: m.entity, Start: m.start, End: m.end, Value: text[m.start:m.end], Canon: m.canon, Rule: m.rule})
	}
	return out
}
