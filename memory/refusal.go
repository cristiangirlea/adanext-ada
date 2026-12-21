package memory

import "fmt"

// Refusal is an answer for the person who asked: a rule says no, or the record is gone.
// Any other error is a fault, whose text can name files and belongs in the log.
type Refusal string

func (r Refusal) Error() string { return string(r) }

func Refusef(format string, args ...any) error { return Refusal(fmt.Sprintf(format, args...)) }
