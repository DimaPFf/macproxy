package macproxy

import (
	"sync"
	"time"
)

// directIPTable — IP, которые резолвились напрямую (ru-зоны/direct-domains).
// Сплит в TUN-режиме доменный: DNS-форвардер запоминает IP прямых ответов,
// диалер отправляет соединения к этим IP мимо туннеля (IP_BOUND_IF).
// Потокобезопасна: диалер движка и DNS-форвардер работают из разных горутин.
type directIPTable struct {
	mu sync.Mutex
	m  map[string]time.Time // IP → момент истечения
}

func newDirectIPTable() *directIPTable {
	return &directIPTable{m: map[string]time.Time{}}
}

const (
	directTTLMin = time.Minute
	directTTLMax = time.Hour
)

// clampTTL ограничивает TTL записей [60с, 1ч]: короче — слишком частые
// перерезолвы, длиннее — риск устаревшего IP (CDN, балансировка).
func clampTTL(ttl time.Duration) time.Duration {
	if ttl < directTTLMin {
		return directTTLMin
	}
	if ttl > directTTLMax {
		return directTTLMax
	}
	return ttl
}

// add запоминает IP на ttl (уже ограниченный clampTTL).
func (t *directIPTable) add(ip string, ttl time.Duration) {
	exp := time.Now().Add(ttl)
	t.mu.Lock()
	defer t.mu.Unlock()
	if cur, ok := t.m[ip]; !ok || exp.After(cur) {
		t.m[ip] = exp
	}
	// грубая очистка, чтобы таблица не росла бесконечно
	if len(t.m) > 8192 {
		now := time.Now()
		for k, e := range t.m {
			if now.After(e) {
				delete(t.m, k)
			}
		}
	}
}

// has — IP ещё актуален для прямого доступа?
func (t *directIPTable) has(ip string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	exp, ok := t.m[ip]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(t.m, ip)
		return false
	}
	return true
}
