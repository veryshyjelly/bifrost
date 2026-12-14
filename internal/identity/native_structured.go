package identity

import (
	"math"
	"strings"
	"unicode/utf8"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
)

// NativeStructured carries no device or poll secrets. Only the explicitly
// supported fields are translated into the retained relay request format.
type NativeStructured struct {
	NativeText
	Kind     sdk.MessageType
	Location *sdk.MessageLocation
	Poll     *sdk.ChatHistoryPoll
}

func (n NativeStructured) Valid() bool {
	switch n.Kind {
	case sdk.MsgContact:
		return n.Location == nil && n.Poll == nil && strings.TrimSpace(n.Body) != ""
	case sdk.MsgLocation:
		l := n.Location
		return l != nil && n.Poll == nil && math.Abs(l.Latitude) <= 90 && math.Abs(l.Longitude) <= 180
	case sdk.MsgPoll:
		p := n.Poll
		if p == nil || n.Location != nil || strings.TrimSpace(p.Name) == "" || utf8.RuneCountInString(p.Name) > 255 || len(p.Options) < 2 || len(p.Options) > 12 {
			return false
		}
		seen := map[string]bool{}
		for _, o := range p.Options {
			if strings.TrimSpace(o) == "" || seen[o] {
				return false
			}
			seen[o] = true
		}
		return true
	}
	return false
}
