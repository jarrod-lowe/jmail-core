package api

import (
	"bytes"
	"encoding/json"
)

// AWS takes 6 MB (6,291,556 bytes) from a function. The body of the reply is a string in that, so what sizeOf counts is
// more than the client gets.
//
// A thread gets half, as building a reply takes time and memory, and this function has little of either: 3 MB took 58 MB of
// memory, and 50 ms of a whole CPU, of which 256 MB of memory brings about a seventh.
const (
	maxThreadReply  = 3_000_000
	maxContentReply = 6_000_000
)

// maxNext is more than a cursor takes in a reply.
const maxNext = 100

// room is how many more bytes fit in a reply.
type room int

// take uses the room that a part of the reply needs, if there is enough. A comma after it counts too.
func (r *room) take(part any) bool {
	size := room(sizeOf(part) + 1)
	if size > *r {
		return false
	}
	*r -= size
	return true
}

// sizeOf is how long a part of a reply is when it goes to AWS. rdk writes the reply as JSON, where each <, > and & takes
// six bytes. The whole is then a string in the JSON for AWS, where each " and \ takes another.
func sizeOf(part any) int {
	data, err := json.Marshal(part)
	if err != nil {
		return maxContentReply + 1 // rdk couldn't write it either
	}
	return len(data) + bytes.Count(data, []byte(`"`)) + bytes.Count(data, []byte(`\`))
}
