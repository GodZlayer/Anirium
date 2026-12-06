package main

import (
	"math"
	"math/bits"
	"math/cmplx"
)

// audioLandmark represents a compact spectral peak-pair hash at a specific frame offset.
type audioLandmark struct {
	Frame int    `json:"f"`
	Hash  uint32 `json:"h"`
}

// visualFrameSig holds a 64-bit perceptual dHash and dark-background fraction for a 32x32 frame.
type visualFrameSig struct {
	TimeSec  float64 `json:"t"`
	DHash    uint64  `json:"d"`
	DarkFrac float64 `json:"k"`
}

// radix2FFT performs an in-place Cooley-Tukey radix-2 FFT (len(buf) must be a power of 2).
func radix2FFT(buf []complex128) {
	n := len(buf)
	if n <= 1 {
		return
	}
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			buf[i], buf[j] = buf[j], buf[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size >> 1
		angle := -2 * math.Pi / float64(size)
		wStep := cmplx.Exp(complex(0, angle))
		for start := 0; start < n; start += size {
			w := complex(1, 0)
			for k := 0; k < half; k++ {
				u := buf[start+k]
				v := w * buf[start+k+half]
				buf[start+k] = u + v
				buf[start+k+half] = u - v
				w *= wStep
			}
		}
	}
}

// extractSpectralLandmarks computes Shazam-style constellation peak-pair hashes
// from mono PCM samples (11025 Hz) using 1024-sample Hann windows and 512-sample hop.
func extractSpectralLandmarks(samples []float64) []audioLandmark {
	const (
		winSize = 1024
		hopSize = 512
	)
	if len(samples) < winSize {
		return nil
	}
	bands := [][2]int{{4, 12}, {12, 24}, {24, 48}, {48, 96}, {96, 192}, {192, 384}}
	type framePeak struct {
		frame int
		bin   int
	}
	peaks := make([]framePeak, 0, len(samples)/hopSize*2)
	buf := make([]complex128, winSize)
	hann := make([]float64, winSize)
	for i := 0; i < winSize; i++ {
		hann[i] = 0.5 * (1 - math.Cos(2*math.Pi*float64(i)/float64(winSize-1)))
	}

	frameIdx := 0
	for off := 0; off+winSize <= len(samples); off += hopSize {
		for i := 0; i < winSize; i++ {
			buf[i] = complex(samples[off+i]*hann[i], 0)
		}
		radix2FFT(buf)
		for _, band := range bands {
			bestBin := band[0]
			bestMag := 0.0
			for b := band[0]; b < band[1] && b < winSize/2; b++ {
				mag := cmplx.Abs(buf[b])
				if mag > bestMag {
					bestMag = mag
					bestBin = b
				}
			}
			if bestMag > 1e-3 {
				peaks = append(peaks, framePeak{frame: frameIdx, bin: bestBin})
			}
		}
		frameIdx++
	}

	landmarks := make([]audioLandmark, 0, len(peaks)*2)
	for i := 0; i < len(peaks); i++ {
		anchor := peaks[i]
		paired := 0
		for j := i + 1; j < len(peaks) && paired < 3; j++ {
			dt := peaks[j].frame - anchor.frame
			if dt < 1 {
				continue
			}
			if dt > 24 {
				break
			}
			h := (uint32(anchor.bin&0x1FF) << 18) | (uint32(peaks[j].bin&0x1FF) << 9) | uint32(dt&0x1FF)
			landmarks = append(landmarks, audioLandmark{Frame: anchor.frame, Hash: h})
			paired++
		}
	}
	return landmarks
}

// matchAudioLandmarks aligns a candidate episode's spectral landmarks against a
// known season OP/ED template and returns (offsetFrames, matchRatio).
func matchAudioLandmarks(episode, template []audioLandmark) (int, float64) {
	if len(episode) == 0 || len(template) == 0 {
		return 0, 0
	}
	idx := make(map[uint32][]int, len(template))
	for _, lm := range template {
		idx[lm.Hash] = append(idx[lm.Hash], lm.Frame)
	}
	votes := map[int]int{}
	bestOffset := 0
	bestVotes := 0
	for _, lm := range episode {
		for _, tFrame := range idx[lm.Hash] {
			delta := lm.Frame - tFrame
			votes[delta]++
			if votes[delta] > bestVotes {
				bestVotes = votes[delta]
				bestOffset = delta
			}
		}
	}
	ratio := float64(bestVotes) / float64(len(template))
	if ratio > 1.0 {
		ratio = 1.0
	}
	return bestOffset, ratio
}

// computeDHash32 computes a 64-bit horizontal difference hash (9x8 downsampled)
// and dark-pixel ratio from a 32x32 grayscale frame.
func computeDHash32(gray32 []byte) (uint64, float64) {
	if len(gray32) < 32*32 {
		return 0, 0
	}
	darkCount := 0
	for i := 0; i < 32*32; i++ {
		if gray32[i] < 28 {
			darkCount++
		}
	}
	darkFrac := float64(darkCount) / float64(32*32)

	var grid [8][9]uint32
	for r := 0; r < 8; r++ {
		for c := 0; c < 9; c++ {
			y0 := r * 4
			x0 := (c * 32) / 9
			x1 := ((c + 1) * 32) / 9
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var sum uint32
			var cnt uint32
			for y := y0; y < y0+4 && y < 32; y++ {
				for x := x0; x < x1 && x < 32; x++ {
					sum += uint32(gray32[y*32+x])
					cnt++
				}
			}
			if cnt > 0 {
				grid[r][c] = sum / cnt
			}
		}
	}
	var hash uint64
	bit := uint(0)
	for r := 0; r < 8; r++ {
		for c := 0; c < 8; c++ {
			if grid[r][c] > grid[r][c+1] {
				hash |= 1 << bit
			}
			bit++
		}
	}
	return hash, darkFrac
}

func hammingDistance64(a, b uint64) int {
	return bits.OnesCount64(a ^ b)
}

// refineSkipIntervalWithScreenshots compares the candidate OP/ED frames against the
// recurring season visual template to:
//  1. Trim leading story scenes playing over the song (lead-in) so skip starts only
//     when recurring OP/ED visuals begin.
//  2. Flag SceneActive=true when story visuals span the entire song (mixed/story ED).
func refineSkipIntervalWithScreenshots(base SkipInterval, currentFrames, templateFrames []visualFrameSig) SkipInterval {
	if len(currentFrames) == 0 || len(templateFrames) == 0 {
		return base
	}
	n := len(currentFrames)
	if len(templateFrames) < n {
		n = len(templateFrames)
	}
	matches := make([]bool, n)
	matchedCount := 0
	darkCreditCount := 0
	for i := 0; i < n; i++ {
		dist := hammingDistance64(currentFrames[i].DHash, templateFrames[i].DHash)
		if dist <= 12 {
			matches[i] = true
			matchedCount++
		}
		if currentFrames[i].DarkFrac >= 0.78 {
			darkCreditCount++
		}
	}

	matchRatio := float64(matchedCount) / float64(n)
	darkRatio := float64(darkCreditCount) / float64(n)
	if matchRatio < 0.22 && darkRatio < 0.75 {
		base.SceneActive = true
		base.Confidence = matchRatio
		return base
	}

	// Find first contiguous run of >= 4 matching frames (2.0s at 2fps) to trim lead-in story scene.
	leadRun := 0
	firstMatchIdx := -1
	for i := 0; i < n; i++ {
		if matches[i] {
			leadRun++
			if leadRun >= 4 {
				firstMatchIdx = i - 3
				break
			}
		} else {
			leadRun = 0
		}
	}
	if firstMatchIdx > 0 && currentFrames[firstMatchIdx].TimeSec > base.Start && currentFrames[firstMatchIdx].TimeSec < base.End-15 {
		base.Start = currentFrames[firstMatchIdx].TimeSec
	}
	base.SceneActive = false
	base.Confidence = math.Max(matchRatio, darkRatio)
	return base
}
