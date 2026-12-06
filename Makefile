.PHONY: dev build test proto clean docker-up docker-down k8s-deploy

# ========== 开发 ==========
dev:
	@echo "启动开发环境..."
	cd gateway && go run gateway.go

dev-agent:
	@echo "启动 Python Agent..."
	cd agent && python main.py

# ========== 构建 ==========
build:
	@echo "构建 Go 网关..."
	cd gateway && go build -o bin/gateway.exe gateway.go

build-linux:
	@echo "构建 Go 网关 (Linux)..."
	cd gateway && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o bin/gateway gateway.go

build-docker:
	@echo "构建 Docker 镜像..."
	docker build -t llm-gateway:latest -f deploy/docker/Dockerfile.gateway .
	docker build -t llm-agent:latest -f deploy/docker/Dockerfile.agent .

# ========== 测试 ==========
test:
	@echo "运行 Go 测试..."
	cd gateway && go test -v -race ./...

test-agent:
	@echo "运行 Python 测试..."
	cd agent && python -m pytest -v

test-all: test test-agent

# ========== Protobuf ==========
proto:
	@echo "生成 Protobuf 代码..."
	bash scripts/gen_proto.sh

# ========== 清理 ==========
clean:
	@echo "清理构建产物..."
	rm -rf gateway/bin/
	rm -rf agent/__pycache__/ agent/**/__pycache__/
	rm -rf proto/*.pb.go proto/*_pb2.py proto/*_pb2_grpc.py

# ========== Docker ==========
docker-up:
	@echo "启动中间件..."
	docker-compose -f deploy/docker/docker-compose.yml up -d

docker-down:
	@echo "停止中间件..."
	docker-compose -f deploy/docker/docker-compose.yml down

docker-logs:
	docker-compose -f deploy/docker/docker-compose.yml logs -f

# ========== K8s ==========
k8s-deploy:
	@echo "部署到 K8s..."
	helm upgrade --install llm-gateway deploy/helm/llm-gateway

k8s-uninstall:
	helm uninstall llm-gateway

# ========== 工具 ==========
lint:
	@echo "Go 静态检查..."
	cd gateway && go vet ./...

lint-agent:
	@echo "Python 静态检查..."
	cd agent && ruff check .

fmt:
	@echo "格式化代码..."
	cd gateway && go fmt ./...
	cd agent && ruff format .

# ========== 快捷命令 ==========
all: proto build test