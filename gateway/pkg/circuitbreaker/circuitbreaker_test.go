package circuitbreaker

import (
	"testing"
	"time"
)

func TestStateTransition_ClosedToOpen(t *testing.T) {
	cb := New("test-provider", 3, 10*time.Second, 2)

	// 连续失败 3 次 → Open
	for i := 0; i < 3; i++ {
		if !cb.Allow() {
			t.Fatalf("step %d: should allow before threshold", i)
		}
		cb.RecordFailure()
	}

	// 第 4 次应该被拦截
	if cb.Allow() {
		t.Error("should be blocked after 3 consecutive failures")
	}
	if cb.State() != StateOpen {
		t.Errorf("expected StateOpen, got %s", cb.StateString())
	}
	t.Log("✅ Closed → Open (3 consecutive failures)")
}

func TestStateTransition_OpenToHalfOpen(t *testing.T) {
	cb := New("test-provider", 2, 10*time.Millisecond, 2)

	// 触发熔断
	cb.Allow()
	cb.RecordFailure()
	cb.Allow()
	cb.RecordFailure()

	if cb.State() != StateOpen {
		t.Fatal("should be Open")
	}

	// 等待超时
	time.Sleep(15 * time.Millisecond)

	// 超时后第一次请求进入 HalfOpen
	if !cb.Allow() {
		t.Error("should allow first request after timeout (HalfOpen)")
	}
	if cb.State() != StateHalfOpen {
		t.Errorf("expected StateHalfOpen, got %s", cb.StateString())
	}
	t.Log("✅ Open → HalfOpen (after timeout)")
}

func TestStateTransition_HalfOpenToClosed(t *testing.T) {
	cb := New("test-provider", 1, 5*time.Millisecond, 2)

	// 触发熔断
	cb.RecordFailure()
	time.Sleep(10 * time.Millisecond)

	// HalfOpen → 试探成功 → Closed
	cb.Allow()
	cb.RecordSuccess()

	if cb.State() != StateClosed {
		t.Errorf("expected StateClosed, got %s", cb.StateString())
	}
	t.Log("✅ HalfOpen → Closed (trial success)")
}

func TestStateTransition_HalfOpenBackToOpen(t *testing.T) {
	cb := New("test-provider", 1, 5*time.Millisecond, 2)

	// 触发熔断
	cb.RecordFailure()
	time.Sleep(10 * time.Millisecond)

	// HalfOpen → 试探失败 → 重新 Open
	cb.Allow()
	cb.RecordFailure()

	if cb.State() != StateOpen {
		t.Errorf("expected StateOpen, got %s", cb.StateString())
	}
	t.Log("✅ HalfOpen → Open (trial failed)")
}

func TestHalfOpenMaxReqs(t *testing.T) {
	cb := New("test-provider", 1, 5*time.Millisecond, 1) // max 1 trial

	// 触发熔断
	cb.RecordFailure()
	time.Sleep(10 * time.Millisecond)

	// 第一个试探请求通过
	if !cb.Allow() {
		t.Error("first trial should be allowed")
	}

	// 第二个被拦截（超过 maxReqs）
	if cb.Allow() {
		t.Error("second trial should be blocked (maxReqs=1)")
	}
	t.Log("✅ HalfOpen maxReqs limit enforced")
}

func TestManager_MultipleProviders(t *testing.T) {
	mgr := NewManager(Config{
		FailureThreshold: 2,
		Timeout:          10 * time.Second,
		HalfOpenMaxReqs:  2,
	})

	// provider A 熔断, provider B 正常
	mgr.RecordFailure("openai")
	mgr.RecordFailure("openai")

	if mgr.Allow("openai") {
		t.Error("openai should be blocked")
	}
	if !mgr.Allow("deepseek") {
		t.Error("deepseek should be allowed (independent)")
	}

	states := mgr.AllStates()
	if states["openai"] != "open" {
		t.Errorf("openai state should be 'open', got '%s'", states["openai"])
	}
	if states["deepseek"] != "closed" {
		t.Errorf("deepseek state should be 'closed', got '%s'", states["deepseek"])
	}
	t.Logf("All states: %v", states)
}

// ========== Benchmark ==========

func BenchmarkCircuitBreaker_Allow(b *testing.B) {
	cb := New("bench", 3, 60*time.Second, 5)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cb.Allow()
	}
}

func BenchmarkCircuitBreaker_RecordSuccess(b *testing.B) {
	cb := New("bench", 3, 60*time.Second, 5)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cb.RecordSuccess()
	}
}