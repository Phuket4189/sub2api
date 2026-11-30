# 离线评分 worker 协议

Python 3.10+ 与 numpy；无需 Flask、网络连接或提供商凭据。每次进程从 stdin 读取一个 JSON，stdout 返回一个 JSON。父进程应限制超时和内存，不把 stdout 当作 shell 命令执行。

入口：`python worker/score.py`。worker 与 `upstream/` 必须保持相邻目录结构。

- `{"op":"challenges"}`：返回三个随机挑战 `{id, expected_count, prompt}`，数量范围 292–332。
- `{"op":"models"}`：返回固定指纹库 17 个精确模型 ID。
- `{"op":"score","expected_model":"gpt-6-astra","outputs":[{"challenge_id":"...","expected_count":300,"text":"...","complete":true,"error":""},...]}`：必须恰好三个完整结果，输出 `status`、`attributed_model`、`probability`、`margin`、`expected_probability`、诊断和来源 hash。

`status` 是 `consistent`、`mismatch` 或 `inconclusive`。三份完整且数量、范围均符合挑战的回答，按上游三题平均后的 top1 与所配置的精确模型 ID 比较；不要求每题预测相同。可选 `min_probability` 和 `min_margin` 默认 0，只有管理员明确配置后才作为低置信过滤条件。未知模型/alias、请求失败、输出未完成、样本不足、非法数字语法和评分异常均为 inconclusive，不能触发暂停。

没有擅自归一化模型别名：`gpt-6-astra-excel`、`gpt-6-astra-latest` 等不在库内。需在插件配置中明确选择上游参考 ID，不应暗中映射。

概率是固定 17 类闭集的 softmax 权重，不是提供商来源认证，也不能证明集合外模型身份。上游 3 题 CV 100% 是 204 个交叉验证样本的记录，不是生产环境的正确率保证。新版本模型、系统提示词及采样设置可能影响结果。

数值特征与加权评分直接来自固定提交，不修改原算法、指纹库或校准参数。外围仍要求三个独立请求均有成功完成的协议终态，且回答是纯整数序列，允许逗号/空格/换行和完整方括号或单一代码围栏。混杂正文、负数、小数、不闭合数组/围栏、协议中断或错误均不评分。

完整的纯整数回答按上游规则过滤到 1–355，各题至少保留 `max(80, ceil(expected_count * 0.55))` 个有效数后，才用三份原始回答调用原版评分器。任何一题数量不等于目标值或含越界值，都会保留 `status=inconclusive`、`reason=sample_quality_deviation`，同时返回完整候选排名、预期模型权重和校准数据，供人工参考，不能触发暂停。不会补齐、排序或替换回答中的数字；任一题有效数不足则整批不评分，不以一两题代替三题。

`diagnostics` 记录各题 `received_numbers`（原始数量）、`parsed_numbers`（过滤后数量）、`expected_numbers`、`minimum_numbers`、`discarded_out_of_range`、`count_difference`（原始数量减目标）、`warnings` 和 `accepted`（是否达到评分样本量）。诊断有偏差时，即使参考第一名与预期相同，也不返回 consistent。worker 输出不包含挑战回答正文。历史结果保留当时的校验结论，使用新规则离线复核应另外标明时间与规则。

上游固定版本：`d4131b30243dfa05e70180b5eedde742103f1d73`（2026-10-01）；来源为 https://github.com/xqy2006/ModelTrace 。本次新增 `claude-sonnet-5-5` 并同步完整全局特征与校准库，`gpt-6-astra` 的 36 份参考样本没有更新。MIT 版权与许可证保留在 `upstream/LICENSE`，逐文件校验值见 `upstream/PROVENANCE.json`。
