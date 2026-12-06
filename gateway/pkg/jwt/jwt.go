// Package jwt JWT 令牌生成与校验
package jwt

import (
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Claims JWT 载荷
type Claims struct {
	UserID uint   `json:"user_id"`
	Role   string `json:"role"` // user | admin
	jwt.RegisteredClaims
}

// Generate 生成 JWT Token
func Generate(secret string, expireSeconds int64, userID uint, role string) (token string, expiresAt int64, err error) {
	now := time.Now()
	expiresAt = now.Add(time.Duration(expireSeconds) * time.Second).Unix()

	claims := &Claims{
		UserID: userID,
		Role:   role,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Unix(expiresAt, 0)),
			IssuedAt:  jwt.NewNumericDate(now),
			Issuer:    "llm-gateway",
		},
	}

	token, err = jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		return "", 0, fmt.Errorf("生成 JWT 失败: %w", err)
	}
	return token, expiresAt, nil
}

// Parse 解析 JWT Token，返回载荷
func Parse(secret, tokenStr string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("非预期的签名方法: %v", t.Header["alg"])
		}
		return []byte(secret), nil
	})
	if err != nil {
		return nil, fmt.Errorf("JWT 解析失败: %w", err)
	}

	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, fmt.Errorf("JWT Token 无效")
	}

	return claims, nil
}