package pxgrid

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/einarnn/pxgrid-util-go/pubsub"
)

// Topic identifies a pubsub destination for a service.
type Topic struct {
	Service       string // e.g. com.cisco.ise.session
	Name          string // short name, e.g. sessionTopic
	Destination   string // STOMP destination, e.g. /topic/com.cisco.ise.session
	PubSubService string // e.g. com.cisco.ise.pubsub
}

// Broker is one pubsub service node.
type Broker struct {
	NodeName string
	WSURL    string
}

// nonTopicProps are service properties that are never topic names.
var nonTopicProps = []string{"wsPubsubService", "restBaseUrl", "restBaseURL"}

// LookupTopic resolves a topic short name (a property key of the service,
// such as "sessionTopic") into its destination and pubsub service.
func (c *Client) LookupTopic(ctx context.Context, service, topic string) (Topic, error) {
	svcs, err := c.ServiceLookup(ctx, service)
	if err != nil {
		return Topic{}, err
	}
	if len(svcs) == 0 {
		return Topic{}, fmt.Errorf("%w: %s", ErrServiceNotFound, service)
	}
	for _, s := range svcs {
		dest, ok := s.Properties[topic]
		if !ok || slices.Contains(nonTopicProps, topic) {
			continue
		}
		ps := s.Properties["wsPubsubService"]
		if ps == "" {
			return Topic{}, fmt.Errorf("pxgrid: service %s has no wsPubsubService", service)
		}
		return Topic{Service: service, Name: topic, Destination: dest, PubSubService: ps}, nil
	}
	var known []string
	for k := range svcs[0].Properties {
		if !slices.Contains(nonTopicProps, k) {
			known = append(known, k)
		}
	}
	sort.Strings(known)
	return Topic{}, fmt.Errorf("pxgrid: service %s has no topic %q (available: %s)",
		service, topic, strings.Join(known, ", "))
}

// Brokers returns all nodes of a pubsub service, sorted by node name.
func (c *Client) Brokers(ctx context.Context, pubsubService string) ([]Broker, error) {
	svcs, err := c.ServiceLookup(ctx, pubsubService)
	if err != nil {
		return nil, err
	}
	var out []Broker
	for _, s := range svcs {
		if u := s.Properties["wsUrl"]; u != "" {
			out = append(out, Broker{NodeName: s.NodeName, WSURL: u})
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no brokers for %s", ErrServiceNotFound, pubsubService)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeName < out[j].NodeName })
	return out, nil
}

// DialBroker connects and STOMP-CONNECTs to a broker, using this client's
// node name, the broker's access secret, TLS config and discovery override.
// opts.TLSConfig and opts.Logger default to the client's.
func (c *Client) DialBroker(ctx context.Context, b Broker, opts pubsub.Options) (*pubsub.Conn, error) {
	secret, err := c.AccessSecret(ctx, b.NodeName)
	if err != nil {
		return nil, err
	}
	u, err := c.OverrideURL(b.WSURL)
	if err != nil {
		return nil, err
	}
	if opts.TLSConfig == nil {
		opts.TLSConfig = c.cfg.TLSConfig
	}
	if opts.Logger == nil {
		opts.Logger = c.log
	}
	conn, err := pubsub.Dial(ctx, u, c.cfg.NodeName, secret, opts)
	if err != nil {
		return nil, err
	}
	if err := conn.Connect(ctx, b.NodeName); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("pxgrid: STOMP connect to %s: %w", b.NodeName, err)
	}
	return conn, nil
}
