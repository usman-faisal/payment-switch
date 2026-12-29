package iso8583

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

const maxFrame = 4096

var (
	ErrUnknownField = errors.New("iso8583: unknown field")
	ErrFieldLength  = errors.New("iso8583: invalid field length")
	ErrFieldContent = errors.New("iso8583: invalid field content")
	ErrTruncated    = errors.New("iso8583: truncated message")
	ErrTrailing     = errors.New("iso8583: trailing bytes")
	ErrFrameSize    = errors.New("iso8583: invalid frame size")
)

type kind int

const (
	numeric kind = iota
	text
	llNumeric
)

type field struct {
	kind   kind
	length int
}

var fields = map[int]field{
	2:  {llNumeric, 19},
	3:  {numeric, 6},
	4:  {numeric, 12},
	7:  {numeric, 10},
	11: {numeric, 6},
	37: {text, 12},
	39: {text, 2},
	41: {text, 8},
	49: {numeric, 3},
}

type Message struct {
	MTI    string
	Fields map[int]string
}

func New(mti string) *Message {
	return &Message{MTI: mti, Fields: map[int]string{}}
}

func (m *Message) Set(number int, value string) *Message {
	m.Fields[number] = value
	return m
}

func (m *Message) Get(number int) string {
	return m.Fields[number]
}

func (m *Message) Pack() ([]byte, error) {
	if len(m.MTI) != 4 || !digits(m.MTI) {
		return nil, fmt.Errorf("%w: MTI %q", ErrFieldContent, m.MTI)
	}
	numbers := make([]int, 0, len(m.Fields))
	for n := range m.Fields {
		numbers = append(numbers, n)
	}
	sort.Ints(numbers)

	var bitmap uint64
	var body strings.Builder
	for _, n := range numbers {
		spec, ok := fields[n]
		if !ok {
			return nil, fmt.Errorf("%w: %d", ErrUnknownField, n)
		}
		encoded, err := encode(spec, m.Fields[n])
		if err != nil {
			return nil, fmt.Errorf("field %d: %w", n, err)
		}
		bitmap |= 1 << (64 - n)
		body.WriteString(encoded)
	}

	out := make([]byte, 0, 12+body.Len())
	out = append(out, m.MTI...)
	out = binary.BigEndian.AppendUint64(out, bitmap)
	return append(out, body.String()...), nil
}

func Unpack(data []byte) (*Message, error) {
	if len(data) < 12 {
		return nil, ErrTruncated
	}
	m := New(string(data[:4]))
	if !digits(m.MTI) {
		return nil, fmt.Errorf("%w: MTI", ErrFieldContent)
	}
	bitmap := binary.BigEndian.Uint64(data[4:12])
	rest := data[12:]
	for n := 1; n <= 64; n++ {
		if bitmap&(1<<(64-n)) == 0 {
			continue
		}
		spec, ok := fields[n]
		if !ok {
			return nil, fmt.Errorf("%w: %d", ErrUnknownField, n)
		}
		value, remaining, err := decode(spec, rest)
		if err != nil {
			return nil, fmt.Errorf("field %d: %w", n, err)
		}
		m.Fields[n] = value
		rest = remaining
	}
	if len(rest) != 0 {
		return nil, ErrTrailing
	}
	return m, nil
}

func WriteFrame(w io.Writer, m *Message) error {
	body, err := m.Pack()
	if err != nil {
		return err
	}
	frame := binary.BigEndian.AppendUint16(make([]byte, 0, len(body)+2), uint16(len(body)))
	_, err = w.Write(append(frame, body...))
	return err
}

func ReadFrame(r io.Reader) (*Message, error) {
	var header [2]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	size := int(binary.BigEndian.Uint16(header[:]))
	if size == 0 || size > maxFrame {
		return nil, ErrFrameSize
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return Unpack(body)
}

func encode(spec field, value string) (string, error) {
	switch spec.kind {
	case numeric:
		if len(value) > spec.length {
			return "", ErrFieldLength
		}
		if !digits(value) {
			return "", ErrFieldContent
		}
		return strings.Repeat("0", spec.length-len(value)) + value, nil
	case text:
		if len(value) > spec.length {
			return "", ErrFieldLength
		}
		return value + strings.Repeat(" ", spec.length-len(value)), nil
	default:
		if len(value) == 0 || len(value) > spec.length {
			return "", ErrFieldLength
		}
		if !digits(value) {
			return "", ErrFieldContent
		}
		return fmt.Sprintf("%02d%s", len(value), value), nil
	}
}

func decode(spec field, data []byte) (string, []byte, error) {
	length := spec.length
	if spec.kind == llNumeric {
		if len(data) < 2 {
			return "", nil, ErrTruncated
		}
		n, err := strconv.Atoi(string(data[:2]))
		if err != nil || n < 1 || n > spec.length {
			return "", nil, ErrFieldLength
		}
		length = n
		data = data[2:]
	}
	if len(data) < length {
		return "", nil, ErrTruncated
	}
	value := string(data[:length])
	if spec.kind == text {
		return strings.TrimRight(value, " "), data[length:], nil
	}
	if !digits(value) {
		return "", nil, ErrFieldContent
	}
	return value, data[length:], nil
}

func digits(s string) bool {
	for _, c := range []byte(s) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
