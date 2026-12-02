//go:build !keel_lean || keel_ai

package main

// The AI module links the Anthropic SDK (~14 MB); lean builds leave it out.
import _ "github.com/venkymullapudi/keel/internal/llm"
