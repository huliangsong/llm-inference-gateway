#!/bin/bash
# Proto → Go + Python 代码生成脚本
# 运行前确保已安装：protoc, protoc-gen-go, protoc-gen-go-grpc, grpcio-tools

set -e
PROTO_DIR="$(cd "$(dirname "$0")/../proto" && pwd)"
GATEWAY_DIR="$(cd "$(dirname "$0")/../gateway" && pwd)"

echo "==> 生成 Go gRPC 代码..."
cd "$GATEWAY_DIR"
for proto in "$PROTO_DIR"/*.proto; do
    name=$(basename "$proto" .proto)
    echo "    $name.proto → proto/$name/"
    mkdir -p "proto/$name"
    protoc \
        --proto_path="$PROTO_DIR" \
        --go_out=. \
        --go_opt=module=gateway \
        --go-grpc_out=. \
        --go-grpc_opt=module=gateway \
        "$proto"
done

echo "==> 生成 Python gRPC 代码..."
cd "$(dirname "$0")/../agent"
for proto in "$PROTO_DIR"/*.proto; do
    name=$(basename "$proto" .proto)
    echo "    $name.proto → services/${name}_pb2.py"
    python -m grpc_tools.protoc \
        --proto_path="$PROTO_DIR" \
        --python_out=services \
        --grpc_python_out=services \
        "$proto"
done

# 修复 Python 生成文件的 import 路径
cd services
for file in *_pb2_grpc.py; do
    sed -i 's/import \(.*\)_pb2/from . import \1_pb2/' "$file"
done

echo "==> 代码生成完成 ✅"