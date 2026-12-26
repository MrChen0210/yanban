package main

import (
	"testing"
	"time"
)

func TestRoomApprovalWaitsForUserAndCloud(t *testing.T) {
	var s roomApproval
	now := time.Unix(3400, 0)
	expiry := now.Add(time.Minute)
	if e := s.register("route", "id1", "Dot", expiry, now); e != nil {
		t.Fatal(e)
	}
	if e := s.register("dup", "id2", "DOT", expiry, now); e == nil {
		t.Fatal("duplicated name")
	}
	if e := s.activate("route", now); e == nil {
		t.Fatal("activated unapproved")
	}
	if _, e := s.request("route", "Muse", true, now); e == nil {
		t.Fatal("wrong assistant")
	}
	if _, e := s.request("route", "Dot", false, now); e == nil {
		t.Fatal("missing consent flag")
	}
	if x, e := s.request("route", "Dot", true, now); e != nil || x != "pending" {
		t.Fatal(x, e)
	}
	if e := s.decide("route", true, now); e != nil {
		t.Fatal(e)
	}
	if x, e := s.request("route", "Dot", true, now); e != nil || x != "approved" {
		t.Fatal(x, e)
	}
	if _, ok := s.caller("route"); ok {
		t.Fatal("used before cloud confirmation")
	}
	if e := s.activate("route", now); e != nil {
		t.Fatal(e)
	}
	if id, ok := s.caller("route"); !ok || id != "id1" {
		t.Fatal(id, ok)
	}
	if label, ok := s.member("id1"); !ok || label != "Dot" || len(s.ids()) != 1 {
		t.Fatal(label, ok)
	}
	s.revoke("route")
	if _, ok := s.caller("route"); ok {
		t.Fatal("revoked route still active")
	}
	if e := s.register("next", "id3", "Dot", expiry, now); e != nil {
		t.Fatal(e)
	}
	if _, e := s.request("next", "Dot", true, now); e != nil {
		t.Fatal(e)
	}
	if e := s.decide("next", false, now); e != nil {
		t.Fatal(e)
	}
	if _, e := s.request("next", "Dot", true, now); e == nil {
		t.Fatal("denied route restarted")
	}
	if _, e := s.request("next", "Dot", true, expiry); e == nil {
		t.Fatal("expired route accepted")
	}
}
