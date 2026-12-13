package config

import (
	"testing"
	"time"
)

func TestBookingDurationConfiguration(t *testing.T) {
	cfg, err := load(func(string) (string, bool) { return "", false })
	if err != nil || cfg.BookingDuration != 48*time.Hour || cfg.BookingWarning != 6*time.Hour || cfg.BookingExtension != 24*time.Hour {
		t.Fatal("defaults", err)
	}
	for _, value := range []struct{ key, value string }{{"BOOKING_DURATION", "0s"}, {"BOOKING_WARNING", "48h"}, {"BOOKING_EXTENSION", "-1h"}, {"BOOKING_DURATION", "garbage"}, {"BOOKING_DURATION", "8785h"}} {
		_, err := load(func(k string) (string, bool) { return value.value, k == value.key })
		if err == nil {
			t.Fatal("invalid policy", value)
		}
	}
	cfg, err = load(func(k string) (string, bool) {
		switch k {
		case "BOOKING_DURATION":
			return "72h", true
		case "BOOKING_WARNING":
			return "8h", true
		case "BOOKING_EXTENSION":
			return "12h", true
		}
		return "", false
	})
	if err != nil || cfg.BookingDuration != 72*time.Hour || cfg.BookingWarning != 8*time.Hour || cfg.BookingExtension != 12*time.Hour {
		t.Fatal("configured policy", err)
	}
}
