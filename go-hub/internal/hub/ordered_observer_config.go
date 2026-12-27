package hub

// MeshD always runs its load publisher. The Hub reads none of it, so generated
// configs ask for the longest useful silence instead of a round every 2 seconds.
const observerLoadLine = "load_interval_secs = 3600"
