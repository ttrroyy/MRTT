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
	if got := budgets.update("max:shared", "first", report, 100, now); got != 100 {
		t.Fatalf("one device must keep the requested ceiling during a quota event, got %d", got)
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

func TestBindingBudgetKeepsRecentHealthyCapacityAcrossTransientDip(t *testing.T) {
	var budgets bindingWorkerBudgets
	now := time.Unix(1000, 0)
	first := bindingWorkerReport{Device: "a", Demand: 100, Active: 80}
	second := bindingWorkerReport{Device: "b", Demand: 100}
	budgets.update("max:shared", "first", first, 100, now)
	budgets.update("max:shared", "second", second, 100, now)
	first.Active, first.Quota = 25, true
	now = now.Add(5 * time.Second)
	if got := budgets.update("max:shared", "first", first, 100, now); got != 40 {
		t.Fatalf("temporary loss must not be used as the account capacity, got %d", got)
	}
	first.Quota = false
	now = now.Add(10 * time.Second)
	budgets.update("max:shared", "second", second, 100, now)
	now = now.Add(6 * time.Second)
	if got := budgets.update("max:shared", "first", first, 100, now); got <= 40 {
		t.Fatalf("account must be able to probe above the last estimate, got %d", got)
	}
}

func TestBindingBudgetSharesOnlyObservedProviderCapacity(t *testing.T) {
	var budgets bindingWorkerBudgets
	now := time.Unix(1000, 0)
	first := bindingWorkerReport{Device: "a", Demand: 100, Active: 70}
	second := bindingWorkerReport{Device: "b", Demand: 100, Active: 70}
	budgets.update("max:shared", "first", first, 100, now)
	if got := budgets.update("max:shared", "second", second, 100, now); got != 100 {
		t.Fatalf("no observed quota, want the requested 100, got %d", got)
	}
	first.Quota = true
	now = now.Add(5 * time.Second)
	if got := budgets.update("max:shared", "first", first, 100, now); got != 70 {
		t.Fatalf("expected half of the 140 usable streams, got %d", got)
	}
}
