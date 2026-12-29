package telegram

import (
	"regexp"
	"strings"
)

var (
	mathCmdRe    = regexp.MustCompile(`\\([A-Za-z]+)`)
	mathEnvRe    = regexp.MustCompile(`\\(?:begin|end)\{[^{}]*\}`)
	mathAccentRe = regexp.MustCompile(`\\(hat|bar|tilde|vec)\{([^{}])\}`)
	mathFracRe   = regexp.MustCompile(`\\frac\{([^{}]+)\}\{([^{}]+)\}`)
	mathFontRe = regexp.MustCompile(`\\(?:text|mathrm|mathbf|mathit|operatorname|mathsf|mathtt)\{([^{}]*)\}`)
	mathBBRe   = regexp.MustCompile(`\\mathbb\{([A-Za-z])\}`)
	mathCalRe  = regexp.MustCompile(`\\mathcal\{([A-Za-z])\}`)
	mathSupRe  = regexp.MustCompile(`\^(?:\{([^{}]+)\}|([A-Za-z0-9+\-]))`)
	mathSubRe  = regexp.MustCompile(`_(?:\{([^{}]+)\}|([A-Za-z0-9+\-]))`)
)

// looksLikeMath avoids treating currency amounts like "$5 to $10" as inline
// LaTeX math while accepting equations like "$N=3$", "$\lambda_t$", "$x^2$".
func looksLikeMath(s string) bool {
	if s == "" {
		return false
	}
	if strings.ContainsAny(s, `\^_=<>+-*/()[]{}`) {
		return true
	}
	// Single variable like $x$ or $N$.
	if len(s) == 1 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) {
		return true
	}
	return false
}

// renderMath converts common LaTeX math expressions (already HTML-escaped)
// into readable Unicode for Telegram.
func renderMath(s string) string {
	s = strings.TrimSpace(s)
	// Strip \begin{...} / \end{...}, convert \\ to newline and & to space.
	s = mathEnvRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, `\\`, "\n")
	s = strings.ReplaceAll(s, "&amp;", " ")
	s = strings.TrimSpace(s)
	// Convert \hat{x}, \bar{x}, \tilde{x}, \vec{x} using combining marks.
	s = mathAccentRe.ReplaceAllStringFunc(s, func(m string) string {
		sm := mathAccentRe.FindStringSubmatch(m)
		if mark, ok := mathAccents[sm[1]]; ok {
			return sm[2] + mark
		}
		return sm[2]
	})
	// Unwrap \frac{a}{b} -> (a)/(b) or a/b.
	for i := 0; i < 4; i++ {
		next := mathFracRe.ReplaceAllString(s, "($1)/($2)")
		if next == s {
			break
		}
		s = next
	}
	// Unwrap \text{...}, \mathrm{...}, etc.
	for i := 0; i < 4; i++ {
		next := mathFontRe.ReplaceAllString(s, "$1")
		if next == s {
			break
		}
		s = next
	}
	s = mathBBRe.ReplaceAllStringFunc(s, func(m string) string {
		ch := m[len(`\mathbb{`) : len(m)-1]
		if u, ok := mathBB[ch]; ok {
			return u
		}
		return ch
	})
	s = mathCalRe.ReplaceAllStringFunc(s, func(m string) string {
		ch := m[len(`\mathcal{`) : len(m)-1]
		if u, ok := mathCal[ch]; ok {
			return u
		}
		return ch
	})
	// Replace LaTeX commands (\lambda, \Delta, \cdot, etc.).
	s = mathCmdRe.ReplaceAllStringFunc(s, func(m string) string {
		name := m[1:]
		if u, ok := mathSymbols[name]; ok {
			return u
		}
		return m
	})
	// Convert superscripts and subscripts to Unicode where possible.
	s = mathSupRe.ReplaceAllStringFunc(s, func(m string) string {
		sm := mathSupRe.FindStringSubmatch(m)
		arg := sm[1]
		if arg == "" {
			arg = sm[2]
		}
		if u, ok := mapRunes(arg, mathSup); ok {
			return u
		}
		return "^" + arg
	})
	s = mathSubRe.ReplaceAllStringFunc(s, func(m string) string {
		sm := mathSubRe.FindStringSubmatch(m)
		arg := sm[1]
		if arg == "" {
			arg = sm[2]
		}
		if u, ok := mapRunes(arg, mathSub); ok {
			return u
		}
		return "_" + arg
	})
	// Strip remaining grouping braces.
	s = strings.ReplaceAll(s, "{", "")
	s = strings.ReplaceAll(s, "}", "")
	return s
}

func mapRunes(s string, table map[rune]rune) (string, bool) {
	var b strings.Builder
	for _, r := range s {
		u, ok := table[r]
		if !ok {
			return "", false
		}
		b.WriteRune(u)
	}
	return b.String(), true
}

var mathAccents = map[string]string{
	"hat": "\u0302", "bar": "\u0304", "tilde": "\u0303", "vec": "\u20d7",
}

var mathBB = map[string]string{
	"C": "ℂ", "E": "𝔼", "N": "ℕ", "P": "ℙ", "Q": "ℚ", "R": "ℝ", "Z": "ℤ",
}

var mathCal = map[string]string{
	"A": "𝒜", "B": "ℬ", "C": "𝒞", "D": "𝒟", "E": "ℰ", "F": "ℱ", "G": "𝒢",
	"H": "ℋ", "L": "ℒ", "M": "ℳ", "N": "𝒩", "O": "𝒪", "P": "𝒫", "R": "ℛ",
	"S": "𝒮", "T": "𝒯", "U": "𝒰", "X": "𝒳",
}

var mathSymbols = map[string]string{
	// Lowercase Greek
	"alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ",
	"epsilon": "ε", "varepsilon": "ε", "zeta": "ζ", "eta": "η",
	"theta": "θ", "vartheta": "θ", "iota": "ι", "kappa": "κ",
	"lambda": "λ", "mu": "μ", "nu": "ν", "xi": "ξ",
	"pi": "π", "rho": "ρ", "sigma": "σ", "tau": "τ",
	"upsilon": "υ", "phi": "φ", "varphi": "φ", "chi": "χ",
	"psi": "ψ", "omega": "ω",
	// Uppercase Greek
	"Gamma": "Γ", "Delta": "Δ", "Theta": "Θ", "Lambda": "Λ",
	"Xi": "Ξ", "Pi": "Π", "Sigma": "Σ", "Phi": "Φ",
	"Psi": "Ψ", "Omega": "Ω",
	// Operators & relations
	"cdot": "·", "times": "×", "pm": "±", "mp": "∓",
	"le": "≤", "leq": "≤", "ge": "≥", "geq": "≥",
	"ne": "≠", "neq": "≠", "approx": "≈", "equiv": "≡",
	"sim": "∼", "propto": "∝", "infty": "∞",
	"to": "→", "rightarrow": "→", "leftarrow": "←",
	"Rightarrow": "⇒", "Leftarrow": "⇐", "leftrightarrow": "↔", "iff": "⇔",
	"in": "∈", "notin": "∉", "subset": "⊂", "subseteq": "⊆",
	"supset": "⊃", "supseteq": "⊇", "cup": "∪", "cap": "∩",
	"forall": "∀", "exists": "∃", "nabla": "∇", "partial": "∂",
	"sum": "∑", "prod": "∏", "int": "∫", "sqrt": "√",
	"ldots": "…", "dots": "…", "cdots": "⋯",
	"left": "", "right": "", "quad": " ", "qquad": "  ",
}

var mathSup = map[rune]rune{
	'0': '⁰', '1': '¹', '2': '²', '3': '³', '4': '⁴',
	'5': '⁵', '6': '⁶', '7': '⁷', '8': '⁸', '9': '⁹',
	'+': '⁺', '-': '⁻', '=': '⁼', '(': '⁽', ')': '⁾',
	'n': 'ⁿ', 'i': 'ⁱ', 't': 'ᵗ', 'T': 'ᵀ',
}

var mathSub = map[rune]rune{
	'0': '₀', '1': '₁', '2': '₂', '3': '₃', '4': '₄',
	'5': '₅', '6': '₆', '7': '₇', '8': '₈', '9': '₉',
	'+': '₊', '-': '₋', '=': '₌', '(': '₍', ')': '₎',
	'a': 'ₐ', 'e': 'ₑ', 'h': 'ₕ', 'i': 'ᵢ', 'j': 'ⱼ',
	'k': 'ₖ', 'l': 'ₗ', 'm': 'ₘ', 'n': 'ₙ', 'o': 'ₒ',
	'p': 'ₚ', 'r': 'ᵣ', 's': 'ₛ', 't': 'ₜ', 'u': 'ᵤ',
	'v': 'ᵥ', 'x': 'ₓ',
}
