package main

import (
	"testing"
	"time"
)

func TestBindingWorkerBudgetsProtectNewProfilesWhenProviderIsFull(t *testing.T) {
	var budgets bindingWorkerBudgets
	now := time.Unix(1000, 0)
	report := bindingWorkerReport{Device: "a", Demand: 100}
	if got := budgets.update("max:shared", "first", report, 100, now); got != 100 {
		t.Fatalf("single profile should be allowed up to its limit, got %d", got)
	}
	report.Active, report.Quota = 18, true
	now = now.Add(6 * time.Second)
	if got := budgets.update("max:shared", "first", report, 100, now); got != 18 {
		t.Fatalf("expected observed capacity of 18, got %d", got)
	}
	newcomer := bindingWorkerReport{Device: "b", Demand: 100}
	if got := budgets.update("max:shared", "second", newcomer, 100, now); got != 9 {
		t.Fatalf("new profile should receive half of available streams, got %d", got)
	}
	if got := budgets.update("max:shared", "first", bindingWorkerReport{Device: "a", Demand: 100, Active: 9}, 100, now); got != 9 {
		t.Fatalf("existing profile should free capacity, got %d", got)
	}
	if got := budgets.update("max:other", "third", newcomer, 100, now); got != 100 {
		t.Fatalf("unrelated account shared the quota, got %d", got)
	}
	now = now.Add(bindingWorkerTTL + time.Second)
	if got := budgets.update("max:shared", "second", newcomer, 100, now); got != 100 {
		t.Fatalf("expired profiles still count towards sharing, got %d", got)
	}
}
