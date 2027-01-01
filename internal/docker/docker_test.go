package docker

import "testing"

// The rule that decides whether a present image is the one we want. Every
// case here is a state the pipeline has actually been in.
func TestDecide(t *testing.T) {
	cases := []struct {
		name       string
		imageFound bool
		have       string
		want       string
		expect     decision
	}{
		{
			name:       "no image yet",
			imageFound: false,
			want:       "b1eb554",
			expect:     buildFresh,
		},
		{
			name:       "image matches the source commit",
			imageFound: true,
			have:       "b1eb554",
			want:       "b1eb554",
			expect:     buildSkip,
		},
		{
			// 2026-12-31: the checkout moved 105 commits and the image did
			// not. This is the case the whole change exists for.
			name:       "source moved on",
			imageFound: true,
			have:       "bb7c815",
			want:       "b1eb554",
			expect:     buildReplace,
		},
		{
			// Everything built before this code has no label. Unknown origin
			// is not a match, so it is rebuilt once and labelled thereafter.
			name:       "image predates labelling",
			imageFound: true,
			have:       "",
			want:       "b1eb554",
			expect:     buildReplace,
		},
		{
			// osmium: a context built from two repos, so there is no commit
			// to compare against. Falls back to the old existence check
			// rather than rebuilding on every run.
			name:       "source commit unknowable",
			imageFound: true,
			have:       "",
			want:       "",
			expect:     buildSkip,
		},
		{
			// A dirty tree holds content no commit describes, so it must not
			// be read as a clean build of that commit.
			name:       "dirty checkout against a clean image of the same commit",
			imageFound: true,
			have:       "b1eb554",
			want:       "b1eb554-dirty",
			expect:     buildReplace,
		},
		{
			name:       "no image and no knowable commit",
			imageFound: false,
			want:       "",
			expect:     buildFresh,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := decide(c.imageFound, c.have, c.want)
			if got != c.expect {
				t.Errorf("decide(%v, %q, %q) = %v, want %v",
					c.imageFound, c.have, c.want, got, c.expect)
			}
		})
	}
}

func TestDescribeRevision(t *testing.T) {
	if got := describeRevision(""); got != "an unrecorded commit" {
		t.Errorf("describeRevision(%q) = %q", "", got)
	}
	if got := describeRevision("bb7c815"); got != "bb7c815" {
		t.Errorf("describeRevision(%q) = %q", "bb7c815", got)
	}
}
