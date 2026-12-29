# 高速与高多层 PCB 设计、形态与门禁规范

本篇提炼自高多层高速 PCB（DDR/LPDDR、eMMC/TF、USB-C、PCIe、HDMI、MIPI、电源分区、双 BGA）的定量检查与审图方法。全部操作严格走 `easyeda` CLI 与 typed actions；不使用原始 JS 注入通道或桌面 CLI 传输层。

- 在线写入、保存、重载与 `pcb drc` 仍使用 `mil`（y-UP）坐标；
- `easyeda pcb hs` 离线高速检查与圆弧/等长求解内核（`pkg/pcbhs`）内部统一使用 `mm`（y-UP，`1 mil = 0.0254 mm`），导出 playbook 时自动转回 `mil`。

---

## 1. 高速与双 BGA 设计顺序

1. **锁定基线与真实约束**：先做 `pcb dump --include-copper --out board.json` 与 `pcb drc --detailed --json`（宿主支持时），核对叠层、启用铜层、真实球位、装配变体（如 USB-C 正反插、0 Ω DNP 选通）及加工能力。缺资料保留待核，禁止用练习阈值静默放行。
2. **先留通道再定摆位**：固定板框、连接器、安装包络与禁布区。至少比较两种朝向或分层摆法，用真实球位试走最难字节、差分对、时钟与最大电流支路，量最窄连续净宽；通道不足先改摆位或层分配，不靠削窄硬间距、删回流孔或塞无关阻容之间过关。
3. **按模块先走高速**：优先同层短直。必要换层时整组比较两端出口、孔深、残桩、参考面与回流。区分边距、中心距、对内距与对间距（同宽 $W$ 时，中心距 $3W$ 对应边距 $2W$；若规则要求边距 $3W$ 则需 $3W$ 净空，禁止混用）。
4. **先缩长线再补短线**：先消除绕行、孔列与跨组错位造成的离群长线，再在可用直段按真实端点与分层时延预算补短线。双向总线（eMMC/DDR）同时检查读、写，共用铜不重复计长。
5. **重开后独立验收**：`pcb pour-rebuild --all`（或逐层/逐网）→ `save` → `doc reload` → 新鲜 `pcb dump --include-copper` → `pcb drc --detailed --json` → `pcb ratlines --all` → `easyeda pcb hs check`。

---

## 2. 贴盘换层与双面阻焊原则

1. **同层可短直接通就不打孔**：确需换层时，从两端焊盘边同时搜索最近合法孔位，按孔环净距从小到大验证孔壁、引线、双面阻焊开窗、整组路径及全层净距。普通通孔不得入盘。
2. **严禁任意中段换层**：移动器件、改孔径、调整邻近铜或阻焊开窗后必须重新搜索。有更近合法孔位（`closer_sample`）必须采用；无更近解的中段换层（`mid_route` / `outside_search` / `no_local_option`）必须提供绑定当前 `geometrySha256` 的双端试走证据，整网不能豁免。
3. **CLI 映射**：
   - 局部候选搜索：`easyeda pcb hs fanout-propose --board board.json --pad U1.A1 --width-mm 0.12 --drill-mm 0.2 --diam-mm 0.4 --config hs.json --bends --json`
   - 整板贴盘门禁：`easyeda pcb hs fanout-gate --board board.json --config hs.json [--skip-plane-nets] [--nets D+,D-] --json`（exit `0` 通过 / `2` 阻断 / `3` 待核；高密多层板建议加 `--skip-plane-nets` 跳过电源/地缝合过孔）。

---

## 3. 走线形态、锐角与连续圆弧等长

### 3.1 同层锐角与盘边/孔环双出口

- 同网同层的两条出射射线（直线或圆弧切向）夹角 $\theta$ 判定：普通 45° 转弯开口为 135°；$0 < \theta < 90°$ 构成锐角酸阱。
- **交点在焊盘/过孔内不等于自动豁免**：还须检查盘边/孔环实际穿出的双出口夹角与边缘距离；若在盘外仍暴露锐角缝隙，须调整连接位置（如主线经过贴盘孔心再直入盘、支路放到另一层或主干正交 T 接），不得用碎线、覆线或小铜块遮盖。
- 命令行：`easyeda pcb hs acute --board board.json --json`。

### 3.2 45° 相切圆弧与连续圆弧等长

- 普通转向先减绕路和弯折，再用 45° 相切圆弧：退让量 $d = R \tan(22.5°)$，差分对沿共同中心线以共圆心 $R - d$ 与 $R + d$ 偏移（内弧半径须大于半线宽并满足工艺下限）。
- **等长补偿必须使用连续相切圆弧波（`pitch = 2 * radius`）**：禁用梯形、平顶和折线近似补长。单波补长 $\Delta L = 2H - (8 - 2\pi)R$（要求 $H \ge 2R$）。整对补长沿同一中心线等距偏移，禁止一条向上、一条向下反向展开；仅对内失配时局部修短侧并量解耦长度。
- 命令行：
  - 生成单线/差分圆弧或圆弧等长：`easyeda pcb hs round --from spec.json --playbook round.playbook.json --json`（导出严格兼容 `easyeda apply` 的 `version: 1` mil playbook）
  - 写入单条圆弧导线：`easyeda pcb arc --x1 ... --y1 ... --x2 ... --y2 ... --angle 90 --width 6 --net SIG`
  - 重开后审计平顶退化：`easyeda pcb hs tune-audit --board board.json --nets D0,D1 --json`

### 3.3 铜皮轮廓禁尖角

- 所有铜层（`pour-outline` / `poured` / `fill`）的外环与所有内孔环禁止出现直角或锐角（铜侧内角须严格在 $(90°, 270°)$）。外凸尖角（`tip`）与内凹缺口（`notch`）均需 45° 倒角或相切圆弧过渡。
- 整板覆盖（宽高各 ≥ 板框 70%）的**内层/平面矩形铺铜**（`pour-outline` / `poured`）的 4 个 90° 外角单独计入 `advisory`（非阻断）；锐角、内凹缺口、内孔环、局部小铜块与外层铺铜仍计入 `blocking`。
- 命令行：`easyeda pcb hs corners --board board.json --tol-deg 0.02 --json`。

---

## 4. 跨器件分段路径、时延预算与分支残桩

- 串联电阻/AC 耦合电容/切换器两侧必须登记为有序 `segments`，不得只按相同前缀网名凑长度。
- 不同装配变体（如 USB Type-C 正插/反插、共用 eMMC/TF 0 Ω 选择）必须分开对比，未装支路的焊盘和铜仍会形成残桩。
- 分层统计 XY 平面长度与实际经过的过孔 Z 深度；有介质传播延时模型（`layerPsPerMm` / `barrelPsPerMm` / `extraPs`）时分开报告几何 mm 与估算 ps，禁止把平面长度直接等同端到端时延，也禁止混用 `correctionMm` 与 `ps` 模型。
- `hard: true` 的组内只要有任一路径、模型或分支未解析，一律计入 `hardUnresolved` 阻断放行，绝不当作通过。
- 命令行：`easyeda pcb hs budget --board board.json --config budget.json --json`。

---

## 5. 电源分区、参考面与高频接口审图清单

| 类别 | 高危风险与核查要点 |
|---|---|
| **参考面与回流** | 层名标 `GND` ≠ 实铜连续；投影信号走线到实际参考层查开槽、分割、反焊盘合并与窄铜颈；换层跨不同地平面时确认邻近有效贯通地孔。 |
| **电源分区与外层地铜** | 禁把细线膨胀拼成电源面；从入口孔群、最窄截面到全部负载核连续性；外层地铜禁留孤岛与悬臂，新增地孔后复查被切割通道。 |
| **DDR / LPDDR** | 核模式球位与允许的字节/极性交换；DQ/DM 对本字节 DQS、DQS 对 CK、CA/CMD 对 CK 分列；点到点与飞线串接拓扑分开验；保护 VREF 远离高速边沿。 |
| **eMMC / TF / QSPI** | 按真实位宽与工作模式（HS200/HS400 DS）建组；串阻靠真实驱动端；CLK 远离卡检测弹片与供电切换；清除非必要大圆弧绕行。 |
| **USB / Type-C / HDMI / PCIe** | 按正反插分别追踪 USB-C 两套路径；AC 耦合电容同封装、同方向并排对称；高速 ESD 走贯通避免长支线；8 Gbps+ 核损耗、反焊盘、玻纤编织与残桩。 |
| **降压 / LDO / PMIC** | 高频导通/续流回路最小化；SW 面积最小且避开敏感采样线；FB 先单线出脚再在电阻中点分支；裸露焊盘孔阵匹配焊膏方案。 |
| **晶振 / 射频 / 光耦隔离** | 晶振同面短接且禁穿越投影下层信号；射频净空分层核查且馈线按真实叠层设计；光耦/市电隔离带投影所有层禁铜、禁槽桥接，缺安规依据禁签核。 |

---

## 6. 宿主避坑与综合检查入口

1. **底层丝印镜像坑**：部分 EasyEDA Pro 导出器在 GBO 中已自动反向底层文字，额外设 `mirror: true` 会导致装配面二次翻转读反；批量修改前务必先用单条非对称文字对照原始 GBO 与翻面装配图验证。
2. **共线段合并丢线坑**：向同一网络提交连续共线段时，务必在焊盘、过孔与分支节点处显式保留端点；编辑/圆弧化后执行 `save → doc reload → fresh dump`，对照真实线长与 `pcb ratlines --all`。
3. **一次综合离线检查**：
   ```text
   easyeda pcb hs check --board board.json [--config hs-job.json] --json
   ```
   汇总 `acute`、`corners`、`tune-audit`，并在提供 `--config` 时联动执行 `fanout-gate`、`budget`、`plane-web` 与 `silk-outlines`。输出三态 `verdict: pass | fail | review`；本命令为离线几何/约束门禁，不替代原生 `pcb drc --detailed --json`、Gerber CAM 分层审图或人工目检。

---

## 7. 钻后孔阵铜颈、封装外框丝印与 2D 阻抗初算（P2-A）

1. **钻后孔阵铜颈筛查（`plane-web`）**：在声明窗口内计算异于目标平面网的普通通孔间剩余铜颈 `pitch - (odA + odB)/2 - 2*radialMm`（`<=0` 为反焊盘合并），支持 `compareMm` 多组径向退铜对照；盒内出现通孔焊盘/槽或非常规过孔时标为 `unresolved`。
   ```text
   easyeda pcb hs plane-web --board board.json --config plane-web.json --json
   ```
2. **封装原始丝印外框净距与避钻孔（`silk-outlines`）**：直接解析 `.epro2` / `.epru` / folder-based `.epcb2` 中封装层 3/4 `LINE`/`ARC`/`POLY`/`FILL` 笔画（忽略位号与文字），底面按 EasyEDA 原生“先 Y 镜像再旋转平移”规则变换；多 PCB `.epro2` 归档优先按 `--pcb` 选择，未传时自动读取 `--board` 的 `capture.documentUuid`。可选叠加 `--board` 与 `--drills` 查普通通孔钻孔壁到外框净距，并可导出 `--svg` 顶底并排冲突视图。
   ```text
   easyeda pcb hs silk-outlines --project backup.epro2 [--pcb <uuid>] [--board board.json --drills drills.json] [--margin-mm 0.10] [--svg out.svg] --json
   ```
3. **2D 静电场阻抗与传播延时初算（`impedance`）**：零依赖纯 Go IC(0)-CG 有限差分求解器，支持表层微带、偏移带状线、共面波导（`coplanar`）及对称差分奇/偶模（`mode: "odd" | "even"`），支持单对象或数组 JSON。**边界**：仅针对均匀直线准静态 2D 截面，不含色散、铜粗糙度、玻纤编织、蚀刻侧壁、过孔与焊盘效应；叠层介厚与 $E_r$ 须取自板厂叠层表，不能替代板厂阻抗条/TDR 实测。
   ```text
   easyeda pcb hs impedance --from stack.json --json
   ```

---

## 8. 离线配置 JSON 最小 Schema 与易错契约

以下 7 类配置全部采用 **`mm`（y-UP）**（时延为 `ps`）；与 `easyeda pcb hs <subcmd> --help` 保持同步。保存检查点可用 `easyeda pcb save --wait-consistent --consistent-timeout-ms 15000`。

1. **`FanoutConfig`（`fanout-propose` / `fanout-gate`）**：
   ```json
   {
     "ringGapMm": 0.15, "drillGapMm": 0.20, "copperGapMm": 0.127,
     "holeCopperMm": 0.20, "holeHoleMm": 0.25, "stepMm": 0.05, "searchMm": 1.2,
     "trackViaMm": 0.127, "trackHoleMm": 0.20, "edgeMm": 0.30,
     "keepoutsMm": [], "planeNets": ["GND"], "nets": [], "skipPlaneNets": false,
     "mask": {"basis": "fab-spec", "sameMm": 0.05, "foreignMm": 0.10, "leadMm": 0.05, "expansionsMm": {}},
     "proofs": {"geometrySha256": "<from-gate>", "vias": []}
   }
   ```
2. **`pcbHSRoundSpec`（`round`，`mode` 取 `rounded45 | rounded-pair | tune`）**：
   ```json
   {
     "mode": "rounded-pair", "net": "SIG", "leftNet": "DP", "rightNet": "DM",
     "layer": 1, "widthMm": 0.15, "gapMm": 0.15, "radiusMm": 0.60,
     "straightMm": 0.05, "maxDiagMm": 10.0,
     "spine": [{"x": 0, "y": 0}, {"x": 5, "y": 0}, {"x": 7, "y": 2}],
     "jobs": [{"name": "dp", "layer": 1, "widthMm": 0.15, "start": {"x": 0, "y": 0}, "end": {"x": 12, "y": 0}, "extraMm": 2.5, "side": 1, "net": "DP"}],
     "pitchesMm": [0.80], "radiiMm": [0.40],
     "limits": {"maxHeightMm": 2.5, "minGapMm": 0.15, "maxSpreadMm": 0.10, "preferredMm": 0.80, "maxLobes": 12}
   }
   ```
   - `mode: "tune"` 强制 `pitch = 2 * radius`（连续相切圆弧波），否则无解报错。
3. **`BudgetConfig`（`budget`）**：
   ```json
   {
     "basis": "stackup-doc",
     "paths": {"DP": {"variant": "normal", "segments": [{"net": "D+", "startPad": "U1.33", "endPad": "J1.3"}], "correctionMm": 0}},
     "layersZMm": {"1": 0.0, "15": 0.15, "2": 1.60},
     "models": {"DP": {"basis": "fab-stackup", "layerPsPerMm": {"1": 6.0, "2": 7.0}, "barrelPsPerMm": 7.0, "extraPs": 0}},
     "groups": [{"name": "USB", "unit": "mm", "mode": "absolute", "members": ["DP"], "reference": ["DM"], "limit": 0.5, "hard": true}]
   }
   ```
   - **易错点**：`models` 的 key 必须是 **`paths` 中的路径名**（如 `"DP"`），不是自定义模型别名；`layerPsPerMm` key 为 1-based 物理层序，`layersZMm` key 为 CAD 层 ID；`mode: "each"` 必须提供 `reference`。
4. **`PlaneWebWindow`（`plane-web`，支持数组 `[...]` 或 `{"planeWeb":[...]}`）**：
   ```json
   [{"name": "gnd_in2", "basis": "fab-antipad", "layer": 2, "net": "GND", "boxMm": [-13.5, -1.5, -8.5, 3.5], "minWebMm": 0.15, "radialMm": 0.15, "compareMm": [0.12, 0.20], "hard": true}]
   ```
5. **`OutlineDrillSpec`（`silk-outlines --drills`，需同时传 `--board` 且不传 `--window`）**：
   ```json
   {"basis": "fab-drill-margin", "gapMm": 0.15, "hard": false}
   ```
6. **`ImpedanceSpec`（`impedance --from`，支持单对象或数组）**：
   ```json
   {"w": 0.15, "gap": 0.15, "h": 0.10, "t": 0.035, "er": 4.2, "mask": 0.02, "maskEr": 3.8, "step": 0.004, "extent": 26, "coplanar": 0.20, "coverH": 0.20, "coverEr": 4.2, "mode": "odd"}
   ```
   - 省略 `gap` 为单端微带；提供 `coverH`/`coverEr` 为带状线；提供 `coplanar` 为 CPWG；`mode` 取 `"odd" | "even"`。
7. **`pcbHSJobConfig`（`check --config`）**：
   ```json
   {"revision": "r1", "fanout": {}, "budget": {}, "planeWeb": [], "silkProject": "backup.epro2", "outlineMarginMm": 0.10, "outlineDrills": {"basis": "fab", "gapMm": 0.15, "hard": false}, "tolDeg": 0.02, "nets": ["D+", "D-"]}
   ```
