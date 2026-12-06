// Package circuitbreaker 熔断器状态机
// 三状态：Closed(正常) → Open(熔断) → HalfOpen(半开试探) → Closed(恢复)
package circuitbreaker

import (
	"fmt"
	"sync"
	"time"
)

// State 熔断器状态
type State int

const (
	StateClosed   State = iota // 正常：请求通过，计数失败
	StateOpen                  // 熔断：请求直接拒绝
	StateHalfOpen              // 半开：试探性放行少量请求
)

// 你不仅可以给结构体（struct）绑定方法，还可以给任何你自定义的类型（比如 int、string、bool 的别名）绑定方法。

func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half_open"
	default:
		return "unknown"
	}
}

// CircuitBreaker 熔断器
type CircuitBreaker struct {
	mu               sync.RWMutex
	state            State
	failureCount     int           // 当前连续失败次数
	failureThreshold int           // 连续失败 N 次触发熔断
	timeout          time.Duration // 熔断持续时间
	lastFailureTime  time.Time     // 最后一次失败时间
	halfOpenMaxReqs  int           // 半开状态最多试探请求数  目的是半开后放几个请求进去如果有一个失败就重新熔断
	halfOpenCount    int           // 当前半开状态已试探请求数
	name             string        // Provider 名称，用于日志 厂商名不是模型名
}

// New 创建熔断器
func New(name string, failureThreshold int, timeout time.Duration, halfOpenMax int) *CircuitBreaker {
	return &CircuitBreaker{
		name:             name,
		state:            StateClosed, //开始就是关闭
		failureThreshold: failureThreshold,
		timeout:          timeout,
		halfOpenMaxReqs:  halfOpenMax,
	}
}

// Allow 判断请求是否允许通过
// 返回 true 表示放行，false 表示被熔断拦截
func (cb *CircuitBreaker) Allow() bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	now := time.Now()

	switch cb.state {
	case StateClosed:
		return true // 正常状态，放行

	case StateOpen:
		// 检查熔断时间是否已到
		if now.After(cb.lastFailureTime.Add(cb.timeout)) {
			// 进入半开状态
			cb.state = StateHalfOpen
			cb.halfOpenCount = 1 // 本次转换请求计入试探数
			fmt.Printf("[熔断器] %s: Open → HalfOpen（试探恢复）\n", cb.name)
			return true
		}
		return false // 仍在熔断期内

	case StateHalfOpen:
		// 半开状态只放行少量试探请求
		if cb.halfOpenCount < cb.halfOpenMaxReqs {
			cb.halfOpenCount++
			return true
		}
		return false

	default:
		return true
	}
}

// RecordSuccess 记录成功，关闭熔断器
func (cb *CircuitBreaker) RecordSuccess() {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if cb.state == StateHalfOpen {
		cb.state = StateClosed
		cb.failureCount = 0
		fmt.Printf("[熔断器] %s: HalfOpen → Closed（已恢复）\n", cb.name)
	}
	// Closed 状态下成功，重置失败计数
	if cb.state == StateClosed {
		cb.failureCount = 0
	}
}

// RecordFailure 记录失败，可能触发熔断
func (cb *CircuitBreaker) RecordFailure() {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	cb.failureCount++
	cb.lastFailureTime = time.Now()

	if cb.state == StateHalfOpen {
		// 半开状态失败，重新熔断
		cb.state = StateOpen
		fmt.Printf("[熔断器] %s: HalfOpen → Open（试探失败，重新熔断）\n", cb.name)
		return
	}

	if cb.state == StateClosed && cb.failureCount >= cb.failureThreshold {
		cb.state = StateOpen
		fmt.Printf("[熔断器] %s: Closed → Open（连续失败 %d 次）\n", cb.name, cb.failureCount)
	}
}

// State 查询当前状态
func (cb *CircuitBreaker) State() State {
	cb.mu.RLock()
	defer cb.mu.RUnlock()
	return cb.state
}

// StateString 当前状态字符串
func (cb *CircuitBreaker) StateString() string {
	return cb.State().String()
}

// ========== Manager：管理多个 Provider 的熔断器 ==========

// Manager 熔断器管理器
type Manager struct {
	mu       sync.RWMutex
	breakers map[string]*CircuitBreaker // key: provider name 厂商名字
	config   Config
}

// Config 熔断器配置
type Config struct {
	FailureThreshold int           // 连续失败多少次触发熔断
	Timeout          time.Duration // 熔断持续时间
	HalfOpenMaxReqs  int           // 半开状态最多试探请求
}

// NewManager 创建熔断器管理器
func NewManager(cfg Config) *Manager {
	return &Manager{
		breakers: make(map[string]*CircuitBreaker),
		config:   cfg,
	}
}

// GetOrCreate 获取或创建某个 Provider 的熔断器
func (m *Manager) GetOrCreate(name string) *CircuitBreaker {
	m.mu.Lock()
	defer m.mu.Unlock()

	if cb, ok := m.breakers[name]; ok {
		return cb
	}

	cb := New(name, m.config.FailureThreshold, m.config.Timeout, m.config.HalfOpenMaxReqs)
	m.breakers[name] = cb
	return cb
}

// Allow 检查某个 Provider 是否允许调用
func (m *Manager) Allow(name string) bool {
	cb := m.GetOrCreate(name)
	return cb.Allow()
}

// RecordSuccess 记录某个 Provider 调用成功
func (m *Manager) RecordSuccess(name string) {
	cb := m.GetOrCreate(name)
	cb.RecordSuccess()
}

// RecordFailure 记录某个 Provider 调用失败
func (m *Manager) RecordFailure(name string) {
	cb := m.GetOrCreate(name)
	cb.RecordFailure()
}

// AllStates 返回所有 Provider 的熔断状态
func (m *Manager) AllStates() map[string]string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	states := make(map[string]string)
	for name, cb := range m.breakers {
		states[name] = cb.StateString()
	}
	return states
}

// GetFallback 从配置驱动的 Provider 列表中找备选
// 面试金句: "降级列表不是硬编码的，是从配置文件读的，运维改yaml即可调整优先级"
func (m *Manager) GetFallback(allProviders []string, exclude string) (string, error) {
	for _, name := range allProviders {
		if name == exclude {
			continue // 跳过故障 Provider
		}
		if m.Allow(name) {
			return name, nil // 第一个熔断器正常的
		}
	}
	return "", fmt.Errorf("所有 Provider 均不可用: %v", allProviders)
}
