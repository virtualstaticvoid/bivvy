package cli

import "io"

// plainWriter removes terminal control sequences from console output. Guests
// clear the screen, change colours and query the terminal, whose answers would
// end up as input to the user's shell. Sequences may span writes.
type plainWriter struct {
	out     io.Writer
	state   plainState
	midLine bool // the last line has not ended
}

// endLine ends an unfinished last line, such as a login prompt.
func (w *plainWriter) endLine() error {
	if !w.midLine {
		return nil
	}
	_, err := w.Write([]byte("\n"))
	return err
}

type plainState int

const (
	plainText   plainState = iota
	plainEscape            // after ESC
	plainCSI               // in ESC [ ..., up to a final byte
	plainString            // in ESC ] ... and the like, up to BEL or ESC \
	plainC2                // after 0xC2, which starts the UTF-8 form of C1 controls
)

func (w *plainWriter) Write(p []byte) (int, error) {
	text := make([]byte, 0, len(p)+1)
	for _, b := range p {
		if w.state == plainC2 {
			w.state = plainText
			if b >= 0x80 && b < 0xa0 {
				continue
			}
			text = append(text, 0xc2)
		}
		switch {
		case b == 0x1b:
			w.state = plainEscape
		case b == '\n': // also ends a sequence that was cut off
			w.state = plainText
			text = append(text, b)
		case w.state == plainEscape:
			switch {
			case b == '[':
				w.state = plainCSI
			case b == ']' || b == 'P' || b == 'X' || b == '^' || b == '_':
				w.state = plainString
			case b < 0x20 || b > 0x2f: // others are intermediate bytes
				w.state = plainText
			}
		case w.state == plainCSI:
			if b >= 0x40 && b <= 0x7e {
				w.state = plainText
			}
		case w.state == plainString:
			if b == 0x07 {
				w.state = plainText
			}
		case b == 0xc2:
			w.state = plainC2
		case b == '\t' || b >= 0x20 && b != 0x7f:
			text = append(text, b)
		}
	}
	if _, err := w.out.Write(text); err != nil {
		return 0, err
	}
	if len(text) > 0 {
		w.midLine = text[len(text)-1] != '\n'
	}
	return len(p), nil
}
