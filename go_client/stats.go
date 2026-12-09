package main

import (
	"log"
	"sync/atomic"
	"time"
)

const workerLimitLogInterval = 20 * time.Second

type Stats struct {
	TotalBytesUp      atomic.Int64
	TotalBytesDown    atomic.Int64
	ActiveConnections atomic.Int32
	turnLimitLog      atomic.Int64
	profileLimitLog   atomic.Int64
}

func (s *Stats) logWorkerLimit(turnQuota bool) {
	lastLog, message := &s.profileLimitLog, "Достигнут лимит профиля."
	if turnQuota {
		lastLog, message = &s.turnLimitLog, "Лимит TURN."
	}
	now := time.Now().UnixNano()
	last := lastLog.Load()
	if time.Duration(now-last) >= workerLimitLogInterval && lastLog.CompareAndSwap(last, now) {
		log.Printf("[ПОТОКИ] %s Сейчас активно %d. Повторяем автоматически.", message, s.ActiveConnections.Load())
	}
}

func NewStats() *Stats {
	return &Stats{}
}

func (s *Stats) RunLoop(shutdown <-chan struct{}) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	lastSample := time.Now()
	var lastUp, lastDown int64

	for {
		select {
		case <-shutdown:
			return
		case now := <-ticker.C:
			active := s.ActiveConnections.Load()
			up := s.TotalBytesUp.Load()
			down := s.TotalBytesDown.Load()
			totalMB := float64(up+down) / (1024.0 * 1024.0)
			upMB := float64(up) / (1024.0 * 1024.0)
			downMB := float64(down) / (1024.0 * 1024.0)

			elapsed := now.Sub(lastSample).Seconds()
			downRate := int64(float64(down-lastDown) / elapsed)
			upRate := int64(float64(up-lastUp) / elapsed)
			lastSample, lastUp, lastDown = now, up, down
			log.Printf("[СТАТИСТИКА] Активных: %d | Трафик: %.2f МБ | ↓%.2f МБ / ↑%.2f МБ | rate=%d,%d",
				active, totalMB, downMB, upMB, downRate, upRate)
		}
	}
}
