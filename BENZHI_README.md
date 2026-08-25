# BENZHI_README

这是一个基于 Go 实现的后端服务，用于承载 foodlab-assay-control 的业务处理、数据管理与稳定运行。

## 项目说明

- 项目：vance1852/foodlab-assay-control
- 项目用途：Backend platform for a third party food testing laboratory. It covers the regulated path a food sample takes through the laboratory: a client submits an inspection request, the intake desk registers sample units into the legally mandated retention cabinet, analysts schedule accredited assays on calibrated instruments, the quality reviewer accepts or repeats each measurement, and finally the laboratory issues the disposition report and archives the file.
- Go 工具链：`golang:1.22`
- 前端工具链：无

## 标准构建、运行和测试命令

进入容器后执行：

```bash
# 编译
cd '/app' && GOTOOLCHAIN=local go build ./...

# 启动
cd '/app' && GOTOOLCHAIN=local go run ./cmd/server

# 测试
cd '/app' && GOTOOLCHAIN=local go test ./...
```

## Docker 构建和进入容器

```bash
chmod +x build_benzhi_docker.sh
./build_benzhi_docker.sh benzhi-task-378-amd64 linux/amd64
./build_benzhi_docker.sh benzhi-task-378-arm64 linux/arm64
docker run -it benzhi-task-378-amd64:latest
docker run -it --platform linux/arm64 benzhi-task-378-arm64:latest
```

## 题目验证命令

1. 预期退出码 0：`go test ./internal/apptest -run '^TestClosingRequestReturnsEveryRetentionPositionOfOneSlot$' -count=1`
2. 预期退出码 0：`go test ./...`
3. 预期退出码 0：`GOTOOLCHAIN=local go build -buildvcs=false ./... && GOTOOLCHAIN=local go vet ./...`
