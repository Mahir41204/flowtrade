package engine

import (
	"testing"

	"flowtrade/internal/models"

	"github.com/google/uuid"
)

// groupAutomationsByBrokerConnection is the pure partitioning step behind
// W4-04's bounded worker pool (see evaluateAll's own doc comment) -- these
// tests cover the two ways it would be easy to get subtly wrong: dropping
// or reordering an automation, or grouping two automations together (or
// apart) that shouldn't be.

func TestGroupAutomationsByBrokerConnectionGroupsSharedConnectionsTogetherInOrder(t *testing.T) {
	connA := uuid.New()
	connB := uuid.New()
	a1 := models.Automation{ID: uuid.New(), BrokerConnectionID: &connA}
	a2 := models.Automation{ID: uuid.New(), BrokerConnectionID: &connB}
	a3 := models.Automation{ID: uuid.New(), BrokerConnectionID: &connA}

	order, groups := groupAutomationsByBrokerConnection([]models.Automation{a1, a2, a3})

	if len(order) != 2 {
		t.Fatalf("len(order) = %d, want 2 distinct connection groups", len(order))
	}
	if order[0] != connA || order[1] != connB {
		t.Errorf("order = %v, want [connA, connB] in first-seen order", order)
	}
	if got := groups[connA]; len(got) != 2 || got[0].ID != a1.ID || got[1].ID != a3.ID {
		t.Errorf("groups[connA] = %+v, want [a1, a3] in original order", got)
	}
	if got := groups[connB]; len(got) != 1 || got[0].ID != a2.ID {
		t.Errorf("groups[connB] = %+v, want [a2]", got)
	}
}

func TestGroupAutomationsByBrokerConnectionGivesANilConnectionItsOwnGroup(t *testing.T) {
	conn := uuid.New()
	withConn := models.Automation{ID: uuid.New(), BrokerConnectionID: &conn}
	noConn1 := models.Automation{ID: uuid.New(), BrokerConnectionID: nil}
	noConn2 := models.Automation{ID: uuid.New(), BrokerConnectionID: nil}

	order, groups := groupAutomationsByBrokerConnection([]models.Automation{withConn, noConn1, noConn2})

	if len(order) != 3 {
		t.Fatalf("len(order) = %d, want 3 -- two automations with a nil BrokerConnectionID must never be merged into one group", len(order))
	}
	if got := groups[conn]; len(got) != 1 || got[0].ID != withConn.ID {
		t.Errorf("groups[conn] = %+v, want [withConn]", got)
	}
	for _, auto := range []models.Automation{noConn1, noConn2} {
		got := groups[auto.ID]
		if len(got) != 1 || got[0].ID != auto.ID {
			t.Errorf("groups[%s] = %+v, want a single-element group containing itself", auto.ID, got)
		}
	}
}

func TestGroupAutomationsByBrokerConnectionDropsNoAutomations(t *testing.T) {
	var autos []models.Automation
	conn := uuid.New()
	for i := 0; i < 20; i++ {
		c := conn
		if i%3 == 0 {
			c = uuid.New()
		}
		autos = append(autos, models.Automation{ID: uuid.New(), BrokerConnectionID: &c})
	}

	_, groups := groupAutomationsByBrokerConnection(autos)

	total := 0
	for _, g := range groups {
		total += len(g)
	}
	if total != len(autos) {
		t.Errorf("total automations across all groups = %d, want %d -- grouping must never drop or duplicate an automation", total, len(autos))
	}
}

func TestGroupAutomationsByBrokerConnectionHandlesEmptyInput(t *testing.T) {
	order, groups := groupAutomationsByBrokerConnection(nil)
	if len(order) != 0 || len(groups) != 0 {
		t.Errorf("order=%v groups=%v, want both empty for no automations", order, groups)
	}
}
