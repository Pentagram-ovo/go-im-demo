package filter

import (
	"bufio"
	"os"
	"sync"
)

type DFAFilter struct {
	root *trieNode
	mu   sync.RWMutex
}

type trieNode struct {
	children map[rune]*trieNode
	isEnd    bool
}

func NewDFAFilter() *DFAFilter {
	return &DFAFilter{
		root: &trieNode{children: make(map[rune]*trieNode)},
	}
}

func (f *DFAFilter) LoadFromFile(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	f.mu.Lock()
	defer f.mu.Unlock()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		word := scanner.Text()
		if word == "" {
			continue
		}
		f.insert(word)
	}
	return scanner.Err()
}

func (f *DFAFilter) insert(word string) {
	node := f.root
	for _, ch := range word {
		if node.children[ch] == nil {
			node.children[ch] = &trieNode{children: make(map[rune]*trieNode)}
		}
		node = node.children[ch]
	}
	node.isEnd = true
}

func (f *DFAFilter) AddWord(word string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.insert(word)
}

// Contains 检测文本是否包含敏感词
func (f *DFAFilter) Contains(text string) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()

	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		node := f.root
		for j := i; j < len(runes); j++ {
			ch := runes[j]
			if node.children[ch] == nil {
				break
			}
			node = node.children[ch]
			if node.isEnd {
				return true
			}
		}
	}
	return false
}

// FindOne 返回第一个匹配到的敏感词
func (f *DFAFilter) FindOne(text string) string {
	f.mu.RLock()
	defer f.mu.RUnlock()

	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		node := f.root
		for j := i; j < len(runes); j++ {
			ch := runes[j]
			if node.children[ch] == nil {
				break
			}
			node = node.children[ch]
			if node.isEnd {
				return string(runes[i : j+1])
			}
		}
	}
	return ""
}

// Replace 将敏感词替换为指定字符
func (f *DFAFilter) Replace(text string, mask rune) string {
	f.mu.RLock()
	defer f.mu.RUnlock()

	runes := []rune(text)
	result := make([]rune, len(runes))
	copy(result, runes)

	for i := 0; i < len(runes); i++ {
		node := f.root
		matchEnd := -1
		for j := i; j < len(runes); j++ {
			ch := runes[j]
			if node.children[ch] == nil {
				break
			}
			node = node.children[ch]
			if node.isEnd {
				matchEnd = j
			}
		}
		if matchEnd >= i {
			for k := i; k <= matchEnd; k++ {
				result[k] = mask
			}
			i = matchEnd
		}
	}
	return string(result)
}

var DefaultFilter = NewDFAFilter()
