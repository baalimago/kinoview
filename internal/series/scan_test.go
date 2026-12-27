package series

import "testing"

func TestNewScanner_Thresholds(t *testing.T) {
	t.Parallel()
	t.Run("newscanner.1 a MinCosine of 0.90 finds the repeat and 1.01 does not", func(t *testing.T) {
		content := runVectors(1, 12)
		a := episodeOf("ep-a", 40)
		b := episodeOf("ep-b", 40)
		placeRun(&a, 0, content)
		placeRun(&b, 20, content)
		fingerprints := []Fingerprint{a, b}

		loose := DefaultParams()
		loose.MinCosine = 0.90
		if got := NewScanner(loose).Scan(fingerprints); len(got) != 1 {
			t.Fatalf("expected a candidate at MinCosine 0.90, got %+v", got)
		}
		tight := DefaultParams()
		tight.MinCosine = 1.01
		if got := NewScanner(tight).Scan(fingerprints); len(got) != 0 {
			t.Fatalf("expected no candidate at MinCosine 1.01, got %+v", got)
		}
	})
}

func TestNewScanner_DeterministicCandidates(t *testing.T) {
	t.Parallel()
	t.Run("newscanner.1 the same Params value always yields the same candidates", func(t *testing.T) {
		content := runVectors(1, 16)
		a := episodeOf("ep-a", 60)
		b := episodeOf("ep-b", 80)
		placeRun(&a, 0, content)
		placeRun(&b, 30, content)
		p := DefaultParams()

		first := candidateJSON(t, NewScanner(p).Scan([]Fingerprint{a, b}))
		second := candidateJSON(t, NewScanner(p).Scan([]Fingerprint{a, b}))
		if first != second {
			t.Fatalf("two scanners over one Params value differ:\nfirst  %s\nsecond %s", first, second)
		}
		if first == "null" {
			t.Fatal("expected the shared run to yield a candidate")
		}
	})
}

func TestScanner_ZeroParams(t *testing.T) {
	t.Parallel()
	t.Run("scanner.scan.4 zero parameters yield no candidates and no panic", func(t *testing.T) {
		content := runVectors(1, 12)
		a := episodeOf("ep-a", 40)
		b := episodeOf("ep-b", 40)
		placeRun(&a, 0, content)
		placeRun(&b, 20, content)
		if got := NewScanner(Params{}).Scan([]Fingerprint{a, b}); len(got) != 0 {
			t.Fatalf("expected no candidates for zero parameters, got %+v", got)
		}
	})
}
