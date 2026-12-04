package main

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

func TestWindowAndStrictThreshold(t *testing.T) {
	var w window
	for i := 0; i < 50; i++ {
		// Mean 100, population sigma 5.
		v := 95 + 10*(i%2)
		if s := w.observe(Event{time.Now(), 40, float64(v)}); s.Ready {
			t.Fatal("scored before 50 baseline points")
		}
	}
	s := w.observe(Event{time.Now(), 60, 110})
	if !s.Ready || s.Count != 50 || s.Processed != 51 || s.Anomaly ||
		s.Z == nil || math.Abs(*s.Z-2) > 1e-12 || math.Abs(s.Forecast-100.3) > 1e-12 {
		t.Fatalf("unexpected boundary result: %+v", s)
	}
}

func TestFlatWindow(t *testing.T) {
	var w window
	for i := 0; i < 50; i++ {
		w.observe(Event{time.Now(), 40, 100})
	}
	if s := w.observe(Event{time.Now(), 40, 200}); !s.Anomaly || s.Z != nil {
		t.Fatalf("flat-baseline convention: %+v", s)
	}
}

func TestSynthetic(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	var w window
	var tp, tn, fp, fn, forecastN, forecastOK int
	var absoluteRateError float64
	for i := 0; i < 5000; i++ {
		normalRPS := 100 + 8*math.Sin(float64(i)/180) + 12*(rng.Float64()-.5)
		injected := i >= windowSize && i%83 == 0
		rps := normalRPS
		if injected {
			rps += 46
		}
		prediction := w.last.Forecast
		s := w.observe(Event{time.Unix(int64(i), 0), 42, rps})
		if !s.Ready {
			continue
		}
		switch {
		case injected && s.Anomaly:
			tp++
		case injected:
			fn++
		case s.Anomaly:
			fp++
		default:
			tn++
		}
		if !injected {
			relative := math.Abs(prediction-rps) / rps
			absoluteRateError += relative
			forecastN++
			if relative <= .10 {
				forecastOK++
			}
		}
	}
	accuracy := float64(tp+tn) / float64(tp+tn+fp+fn)
	fpr := float64(fp) / float64(fp+tn)
	forecastAccuracy := float64(forecastOK) / float64(forecastN)
	recall := float64(tp) / float64(tp+fn)
	t.Logf("TP=%d TN=%d FP=%d FN=%d accuracy=%.4f FPR=%.4f recall=%.4f forecast_10pct=%d/%d (%.4f) MAPE=%.4f",
		tp, tn, fp, fn, accuracy, fpr, recall, forecastOK, forecastN, forecastAccuracy, absoluteRateError/float64(forecastN))
	if accuracy <= .70 || fpr >= .10 || forecastAccuracy <= .70 || recall <= .70 {
		t.Fatal("synthetic quality target missed")
	}
}
