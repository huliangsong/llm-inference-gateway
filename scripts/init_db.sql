-- ============================================
-- LLM Gateway 数据库初始化脚本
-- Docker Compose 启动时自动执行
-- ============================================

CREATE DATABASE IF NOT EXISTS llm_gateway
  DEFAULT CHARACTER SET utf8mb4
  DEFAULT COLLATE utf8mb4_unicode_ci;

USE llm_gateway;

-- ========== 用户表 ==========
CREATE TABLE IF NOT EXISTS users (
    id          BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    email       VARCHAR(255)  NOT NULL UNIQUE,
    password    VARCHAR(255)  NOT NULL COMMENT 'bcrypt 加密',
    role        VARCHAR(20)   NOT NULL DEFAULT 'user' COMMENT 'user | admin',
    status      VARCHAR(20)   NOT NULL DEFAULT 'active' COMMENT 'active | disabled',
    created_at  DATETIME      NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  DATETIME      NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_email (email),
    INDEX idx_role (role)
) ENGINE=InnoDB;

-- ========== API Key 表 ==========
CREATE TABLE IF NOT EXISTS api_keys (
    id            BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    user_id       BIGINT UNSIGNED NOT NULL,
    key_value     VARCHAR(64)   NOT NULL UNIQUE COMMENT 'SHA256 hash',
    name          VARCHAR(100)  NOT NULL DEFAULT 'default',
    status        VARCHAR(20)   NOT NULL DEFAULT 'active' COMMENT 'active | revoked',
    monthly_limit BIGINT        NOT NULL DEFAULT 1000000 COMMENT '月度 Token 限额',
    used_tokens   BIGINT        NOT NULL DEFAULT 0,
    created_at    DATETIME      NOT NULL DEFAULT CURRENT_TIMESTAMP,
    expires_at    DATETIME      DEFAULT NULL,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    INDEX idx_key (key_value),
    INDEX idx_user (user_id)
) ENGINE=InnoDB;

-- ========== Token 消耗明细表 ==========
CREATE TABLE IF NOT EXISTS token_usage (
    id               BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    user_id          BIGINT UNSIGNED NOT NULL,
    api_key_id       BIGINT UNSIGNED NOT NULL,
    model            VARCHAR(50)   NOT NULL,
    prompt_tokens    INT UNSIGNED  NOT NULL DEFAULT 0,
    completion_tokens INT UNSIGNED NOT NULL DEFAULT 0,
    total_tokens     INT UNSIGNED  NOT NULL DEFAULT 0,
    cost             DECIMAL(10,6) NOT NULL DEFAULT 0 COMMENT 'USD',
    cached           TINYINT(1)    NOT NULL DEFAULT 0,
    latency_ms       INT UNSIGNED  NOT NULL DEFAULT 0,
    status           VARCHAR(20)   NOT NULL DEFAULT 'success' COMMENT 'success | error',
    error_msg        TEXT          DEFAULT NULL,
    request_id       VARCHAR(36)   NOT NULL,
    created_at       DATETIME      NOT NULL DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_user (user_id),
    INDEX idx_key (api_key_id),
    INDEX idx_model (model),
    INDEX idx_created (created_at),
    INDEX idx_request_id (request_id)
) ENGINE=InnoDB;

-- ========== 异步任务表 ==========
CREATE TABLE IF NOT EXISTS async_tasks (
    id          BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    task_id     VARCHAR(36)   NOT NULL UNIQUE,
    user_id     BIGINT UNSIGNED NOT NULL,
    model       VARCHAR(50)   NOT NULL,
    status      VARCHAR(20)   NOT NULL DEFAULT 'pending' COMMENT 'pending | running | completed | failed',
    request     JSON          NOT NULL,
    result      JSON          DEFAULT NULL,
    error_msg   TEXT          DEFAULT NULL,
    retry_count TINYINT UNSIGNED NOT NULL DEFAULT 0,
    created_at  DATETIME      NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  DATETIME      NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    completed_at DATETIME     DEFAULT NULL,
    INDEX idx_task_id (task_id),
    INDEX idx_user (user_id),
    INDEX idx_status (status)
) ENGINE=InnoDB;

-- ========== 审计日志表 ==========
CREATE TABLE IF NOT EXISTS audit_logs (
    id          BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    user_id     BIGINT UNSIGNED DEFAULT NULL,
    action      VARCHAR(50)   NOT NULL COMMENT 'chat | create_key | login | register',
    detail      JSON          DEFAULT NULL,
    ip          VARCHAR(45)   DEFAULT NULL,
    user_agent  VARCHAR(500)  DEFAULT NULL,
    created_at  DATETIME      NOT NULL DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_user (user_id),
    INDEX idx_action (action),
    INDEX idx_created (created_at)
) ENGINE=InnoDB;