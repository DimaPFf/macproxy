package macproxy

import (
	"testing"
	"time"
)

func TestClampTTL(t *testing.T) {
	cases := []struct{ in, want time.Duration }{
		{30 * time.Second, time.Minute},
		{5 * time.Minute, 5 * time.Minute},
		{2 * time.Hour, time.Hour},
	}
	for _, c := range cases {
		if got := clampTTL(c.in); got != c.want {
			t.Fatalf("clampTTL(%v) = %v, хочу %v", c.in, got, c.want)
		}
	}
}

func TestDirectIPTable(t *testing.T) {
	tab := newDirectIPTable()
	if tab.has("1.2.3.4") {
		t.Fatal("пустая таблица: has(1.2.3.4) = true")
	}
	tab.add("1.2.3.4", time.Minute)
	if !tab.has("1.2.3.4") {
		t.Fatal("после add: has(1.2.3.4) = false")
	}
	// истёкшая запись не считается прямой
	tab.add("5.6.7.8", -time.Second)
	if tab.has("5.6.7.8") {
		t.Fatal("истёкшая запись: has(5.6.7.8) = true")
	}
	// повторный add с большим TTL продлевает, с меньшим — не укорачивает
	tab.add("1.2.3.4", time.Hour)
	tab.add("1.2.3.4", time.Second)
	if !tab.has("1.2.3.4") {
		t.Fatal("has после продления = false")
	}
}
