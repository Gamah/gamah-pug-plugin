package demostats

// LiveRounds picks the match out of everything the demo recorded.
//
// A GPP demo starts at the map load, so before the match it holds the draft warmup, a knife round
// (a real round, warmup off), the side choice and the ready warmup. GPP goes live with
// `mp_warmup_end;mp_restartgame 1`, and each restart fires begin_new_match, so the match is the
// non-warmup rounds that end after the last begin_new_match. A round the demo cut off (no end) is
// dropped: it has no winner to count.
func LiveRounds(rounds []Round, matchStarts []int) []Round {
	last := -1
	for _, t := range matchStarts {
		if t > last {
			last = t
		}
	}
	var live []Round
	for _, r := range rounds {
		if r.Warmup || r.End == 0 || r.End <= last {
			continue
		}
		live = append(live, r)
	}
	return live
}

// roundAt is the index into rounds of the round running at tick, or -1.
func roundAt(rounds []Round, tick int) int {
	for i, r := range rounds {
		if tick >= r.Start && tick <= r.End {
			return i
		}
	}
	return -1
}
