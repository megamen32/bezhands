package hub

// passingRefusal tells a disagreement that ends by itself within a moment, so
// worth asking again while the budget lasts. The others stand.
func passingRefusal(reason string) bool {
	switch reason {
	case "coordinator_changed", "writer_unanswered", "roster_in_transition", "invalid_roster":
		return true
	}
	return false
}

// noWriterReason names why no writer was agreed on, by the coordinator's own
// answer: it said nothing, holds another revision of the member list, or cannot
// use its state. Otherwise the members disagree.
func noWriterReason(local, coordinator orderedObservation) string {
	switch {
	case coordinator.Node == "":
		return "writer_unanswered"
	case coordinator.Roster != local.Roster:
		return "roster_in_transition"
	case coordinator.Stalled:
		return "writer_stalled"
	}
	return "peer_unanswered"
}
