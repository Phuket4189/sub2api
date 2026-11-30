package service

import (
	"fmt"
	"math/rand"
	"strings"
)

// BuildQualityBattery creates a fresh, exactly checkable three-part probe.
// Passing is evidence about this request, never proof of model identity.
func BuildQualityBattery(cfg IntelligentTestConfig, seed int64) IntelligentTestConfig {
	r := rand.New(rand.NewSource(seed))
	n, k := 13+r.Intn(5), 4+r.Intn(2)
	a := 1
	for i := 1; i <= k; i++ {
		a = a * (n - k + 2 - i) / i
	}
	x, y, steps := 3+r.Intn(12), 4+r.Intn(13), 7+r.Intn(3)
	sx, sy := x, y
	for i := 1; i <= steps; i++ {
		x, y = (2*x+y+i)%97, (x+3*y+2*i)%89
	}
	b := 100*x + y
	vals := make([]int, 10)
	words := make([]string, 10)
	for i := range vals {
		vals[i] = 3 + r.Intn(17)
		words[i] = fmt.Sprint(vals[i])
	}
	target := vals[0] + vals[2] + vals[4] + vals[6]
	c := 0
	for mask := 0; mask < 1<<10; mask++ {
		if mask&(mask<<1) != 0 {
			continue
		}
		sum, count := 0, 0
		for i, v := range vals {
			if mask&(1<<i) != 0 {
				sum += v
				count++
			}
		}
		if count == 4 && sum == target {
			c++
		}
	}
	cfg.Prompt = fmt.Sprintf(`完成三个独立计算。可以简短推导，最终只给出一行 ANSWER: 整数。不要调用外部工具。
A：长度为 %d 的二进制串，恰好有 %d 个 1，且不存在相邻的两个 1，共多少个？
B：初始 x=%d、y=%d。对 i=1 到 %d 依次执行，每轮同时更新 x=(2*x+y+i) mod 97，y=(x+3*y+2*i) mod 89；两个右侧都使用本轮更新前的 x、y。最后令 B=100*x+y。
C：序列 [%s] 的下标从 1 开始。恰好选 4 个下标，任意两个所选下标都不相邻，且对应数值之和等于 %d，共多少种下标集合？相同数值的不同下标分别计数。
最终答案为 A*100000000+B*10000+C。`, n, k, sx, sy, steps, strings.Join(words, ","), target)
	cfg.ExpectedAnswer = fmt.Sprint(int64(a)*100000000 + int64(b)*10000 + int64(c))
	cfg.AnswerType = "number"
	cfg.AnswerUnit = ""
	cfg.AnswerUnitMode = "none"
	cfg.AnswerFormat = "answer_line"
	cfg.Evaluator = "exact_answer"
	cfg.Execution = nil
	return cfg
}
