package hub

import (
	"sync"
	"testing"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/floating"
)

func threeHubs(t *testing.T) (*floatingNet, *counter) {
	n, c := newFloatingNet(t, "a", "b", "c"), newCounter(t)
	n.record(floating.Record{Name: "counter", Title: "Counter", URL: c.URL})
	return n, c
}

func TestFloatingServerAnswersThroughWhicheverHubLeads(t *testing.T) {
	n, c := threeHubs(t)
	if reply := n.post("a", "/mcp-relay/tools", map[string]any{"target": "mcp:net:counter", "detail": "full"}); len(sliceValue(mapValue(reply["response"])["tools"])) != 2 {
		t.Fatalf("tools: %v", reply)
	}
	if reply := n.call("a", "one"); total(reply) != 1 {
		t.Fatalf("call: %v", reply)
	}
	if reply := n.call("b", "two"); failureCode(reply) != "not_leading" || c.runs.Load() != 1 {
		t.Fatalf("a Hub that does not lead ran it: %v", reply)
	}
	// A new key goes through right after the change, with the old leader gone.
	n.crash("a")
	n.elect("", "b")
	if reply := n.call("b", "three"); total(reply) != 2 {
		t.Fatalf("after the change: %v", reply)
	}
}

// Executed, the answer lost, the leader dead: the same key must not run again.
func TestFloatingCallNeverRunsTwiceAcrossLeaders(t *testing.T) {
	n, c := threeHubs(t)
	release := c.hold()
	defer release()
	go n.call("a", "pay")
	eventually(t, "the call arrives", func() bool { return c.runs.Load() == 1 })
	n.crash("a")
	release()
	n.elect("", "b")
	if reply := n.call("b", "pay", map[string]any{"arguments": map[string]any{"by": 2}}); failureCode(reply) != "idempotency_conflict" {
		t.Fatalf("other arguments: %v", reply)
	}
	for range 2 {
		if reply := n.call("b", "pay"); failureCode(reply) != outcomeUnknownCode || c.runs.Load() != 1 {
			t.Fatalf("runs=%d reply=%v", c.runs.Load(), reply)
		}
	}
}

// The Hub that sent the call outlives the leader and still knows the result.
func TestFloatingCallGoesThroughANeighbourThatKeepsTheResult(t *testing.T) {
	n, c := threeHubs(t)
	n.set(n.blind, "a", true)
	n.set(n.blind, "b", true)
	release := c.hold()
	defer release()
	go n.call("a", "pay")
	eventually(t, "the call arrives", func() bool { return c.runs.Load() == 1 })
	n.crash("a")
	n.elect("", "b")
	release()
	if reply := n.call("b", "pay"); total(reply) != 1 || c.runs.Load() != 1 {
		t.Fatalf("runs=%d reply=%v", c.runs.Load(), reply)
	}
}

func TestFloatingCallThatLeftNoHubMayBeRepeatedWithItsKey(t *testing.T) {
	n, c := threeHubs(t)
	for _, id := range n.ids {
		n.set(n.blind, id, true)
	}
	reply := n.call("a", "pay")
	if failureCode(reply) != "server_unreachable" || mapValue(reply["error"])["executed"] != false {
		t.Fatalf("%v", reply)
	}
	n.set(n.blind, "a", false)
	if reply := n.call("a", "pay"); total(reply) != 1 || c.runs.Load() != 1 {
		t.Fatalf("runs=%d reply=%v", c.runs.Load(), reply)
	}
	// The same key once more gives the first answer.
	if reply := n.call("a", "pay"); total(reply) != 1 || c.runs.Load() != 1 {
		t.Fatalf("runs=%d reply=%v", c.runs.Load(), reply)
	}
}

func TestFloatingCallNeedsAMajorityButAReadDoesNot(t *testing.T) {
	n, c := threeHubs(t)
	n.post("a", "/mcp-relay/tools", map[string]any{"target": "mcp:net:counter"})
	n.set(n.cut, "b", true)
	n.set(n.cut, "c", true)
	if reply := n.call("a", "pay"); failureCode(reply) != "no_majority" || mapValue(reply["error"])["executed"] != false || c.runs.Load() != 0 {
		t.Fatalf("%v", reply)
	}
	if reply := n.call("a", "look", map[string]any{"tool": "read"}); firstString(reply, "status") != "completed" {
		t.Fatalf("read: %v", reply)
	}
	n.set(n.cut, "b", false)
	if reply := n.call("a", "pay"); total(reply) != 1 {
		t.Fatalf("with a majority again: %v", reply)
	}
}

// The former leader was stuck and comes back while the new one already leads.
func TestFloatingCallRunsOnceWithTwoLeaders(t *testing.T) {
	n, c := threeHubs(t)
	for round := range 20 {
		n.elect("", "b")
		n.elect("a", "a")
		n.elect("c", []string{"a", "b"}[round%2])
		key, before := newID(), c.runs.Load()
		var both sync.WaitGroup
		for _, id := range []string{"a", "b"} {
			both.Go(func() { n.call(id, key) })
		}
		both.Wait()
		if ran := c.runs.Load() - before; ran > 1 {
			t.Fatalf("round %d ran %d times", round, ran)
		}
	}
}

// An update restarts all three in a row; new calls must not wait after it.
func TestFloatingCallsGoOnAfterEveryHubRestarted(t *testing.T) {
	n, c := threeHubs(t)
	n.call("a", "before")
	for _, id := range n.ids {
		n.restart(id, true)
	}
	if reply := n.call("a", "after"); total(reply) != 2 {
		t.Fatalf("new call: %v", reply)
	}
	if reply := n.call("a", "before"); total(reply) == 3 || c.runs.Load() != 2 {
		t.Fatalf("repeated call: %v", reply)
	}
	// One crash leaves two that know; after two crashes nobody can tell.
	n.restart("c", false)
	if reply := n.call("a", "one crash"); total(reply) != 3 {
		t.Fatalf("one crash: %v", reply)
	}
	n.restart("b", false)
	if reply := n.call("a", "two crashes"); failureCode(reply) != "no_majority" || c.runs.Load() != 3 {
		t.Fatalf("two crashes: %v", reply)
	}
}

func TestFloatingHubAloneWritesItsCallsDown(t *testing.T) {
	n, c := newFloatingNet(t, "a"), newCounter(t)
	n.record(floating.Record{Name: "counter", URL: c.URL})
	n.call("a", "pay")
	n.restart("a", false)
	if reply := n.call("a", "pay"); failureCode(reply) != outcomeUnknownCode || c.runs.Load() != 1 {
		t.Fatalf("runs=%d reply=%v", c.runs.Load(), reply)
	}
	if reply := n.call("a", "new"); total(reply) != 2 {
		t.Fatalf("new call after a crash: %v", reply)
	}
}
