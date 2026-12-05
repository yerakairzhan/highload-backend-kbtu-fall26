package loadgen

import (
	"context"
	"fmt"
	"strings"

	"sis4/internal/client"
	"sis4/internal/pb"

	"google.golang.org/protobuf/proto"
)

// commentBody is the same 300 bytes for every call.
var commentBody = strings.Repeat("retry with the same idempotency key. ", 10)[:300]

// fetchPostIds pages through the seeded posts; it runs before measuring.
func fetchPostIds(ctx context.Context, c *client.Clients, n int) ([]uint64, error) {
	var ids []uint64
	req := &pb.PostListRequest{Limit: proto.Int32(100)}
	for len(ids) < n {
		page, err := c.Post.ListPosts(ctx, req)
		if err != nil {
			return nil, err
		}
		for _, p := range page.GetPosts() {
			ids = append(ids, p.GetId())
		}
		if page.NextCursor == nil {
			break
		}
		req.Cursor = page.NextCursor
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("server has no posts: is seeding enabled?")
	}
	return ids, nil
}

// loginSeedUsers logs in the first n seeded users and returns their access
// tokens. Every benchmark request carries one of them, as a signed-in app's
// requests do.
func loginSeedUsers(ctx context.Context, c *client.Clients, n int, password string) ([]string, error) {
	tokens := make([]string, n)
	for i := range tokens {
		res, err := c.Auth.Login(ctx, &pb.LoginRequest{
			Username: proto.String(fmt.Sprintf("user_%04d", i+1)), Password: proto.String(password),
		})
		if err != nil {
			return nil, fmt.Errorf("login user_%04d: %w", i+1, err)
		}
		tokens[i] = res.GetAccessToken()
	}
	return tokens, nil
}

