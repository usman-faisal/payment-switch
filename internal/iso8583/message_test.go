package iso8583

import (
	"bytes"
	"encoding/hex"
	"errors"
	"maps"
	"testing"
)

func authorization() *Message {
	return New("0200").
		Set(2, "4111111111111111").
		Set(3, "000000").
		Set(4, "000000012550").
		Set(7, "1229101530").
		Set(11, "000042").
		Set(37, "000000000042").
		Set(41, "TERM0001").
		Set(49, "586")
}

func TestPackProducesExpectedBytes(t *testing.T) {
	packed, err := New("0210").Set(11, "42").Set(39, "00").Pack()
	if err != nil {
		t.Fatal(err)
	}
	want := "30323130" + "0020000002000000" + "303030303432" + "3030"
	if got := hex.EncodeToString(packed); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestRoundTrip(t *testing.T) {
	var buffer bytes.Buffer
	sent := authorization()
	if err := WriteFrame(&buffer, sent); err != nil {
		t.Fatal(err)
	}
	received, err := ReadFrame(&buffer)
	if err != nil {
		t.Fatal(err)
	}
	if received.MTI != sent.MTI || !maps.Equal(received.Fields, sent.Fields) {
		t.Fatalf("got %+v, want %+v", received, sent)
	}
}

func TestPackRejectsInvalidFields(t *testing.T) {
	cases := map[string]struct {
		message *Message
		want    error
	}{
		"letters in amount": {New("0200").Set(4, "12a"), ErrFieldContent},
		"amount too long":   {New("0200").Set(4, "1234567890123"), ErrFieldLength},
		"unknown field":     {New("0200").Set(5, "1"), ErrUnknownField},
		"bad type":          {New("02"), ErrFieldContent},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := c.message.Pack(); !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
}

func TestUnpackRejectsEveryTruncation(t *testing.T) {
	packed, err := authorization().Pack()
	if err != nil {
		t.Fatal(err)
	}
	for i := range packed {
		if _, err := Unpack(packed[:i]); err == nil {
			t.Fatalf("accepted %d of %d bytes", i, len(packed))
		}
	}
	if _, err := Unpack(append(packed, '0')); !errors.Is(err, ErrTrailing) {
		t.Fatalf("got %v, want %v", err, ErrTrailing)
	}
}

func FuzzUnpack(f *testing.F) {
	packed, _ := authorization().Pack()
	f.Add(packed)
	f.Fuzz(func(t *testing.T, data []byte) {
		message, err := Unpack(data)
		if err != nil {
			return
		}
		again, err := message.Pack()
		if err != nil {
			t.Fatalf("decoded message does not encode: %v", err)
		}
		if _, err := Unpack(again); err != nil {
			t.Fatal(err)
		}
	})
}
