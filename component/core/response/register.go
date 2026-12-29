package response

import "sync"

var (
	registerMu sync.RWMutex
	globalEnc  Encoder
	ready      bool
)

// MustRegister 注册 Encoder，进程内仅允许调用一次。
// 使用标准 HTTP 预设时可在启动前调用本函数，否则预设自动注册 DefaultEncoder。
// 低层启动路径可在 main 中显式调用本函数。enc 为 nil 或重复注册时 panic。禁止在包 init 中调用。
func MustRegister(enc Encoder) {
	if enc == nil {
		panic("response: Encoder 不能为 nil")
	}
	registerMu.Lock()
	defer registerMu.Unlock()
	if ready {
		panic("response: Encoder 已注册，禁止重复注册")
	}
	globalEnc = enc
	ready = true
}

// MustReady 断言 Encoder 已完成注册。
// 自行装配 HTTP 服务时可在初始化阶段调用，提前发现未注册的编码器。
func MustReady() {
	registerMu.RLock()
	defer registerMu.RUnlock()
	if !ready {
		panic("response: 未注册 Encoder；boot.Run 默认注册 DefaultEncoder，低层启动路径请在 main 中调用 response.MustRegister")
	}
}

// Enc 返回已注册的全局 Encoder。
// 未注册时 panic。
func Enc() Encoder {
	registerMu.RLock()
	defer registerMu.RUnlock()
	if !ready || globalEnc == nil {
		panic("response: 未注册 Encoder；boot.Run 默认注册 DefaultEncoder，低层启动路径请在 main 中调用 response.MustRegister")
	}
	return globalEnc
}

// Registered 返回当前进程是否已完成 Encoder 注册，供诊断或观测旁路判断。
func Registered() bool {
	registerMu.RLock()
	defer registerMu.RUnlock()
	return ready
}

// resetRegisterForTest 清空全局注册状态，仅供本包测试使用。
func resetRegisterForTest() {
	registerMu.Lock()
	defer registerMu.Unlock()
	globalEnc = nil
	ready = false
}
