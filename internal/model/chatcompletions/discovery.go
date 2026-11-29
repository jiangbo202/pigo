package chatcompletions

import "github.com/jiangbo202/pigo/internal/model/modelcatalog"

func (c *Client) CatalogSource() modelcatalog.Source {
	return modelcatalog.ForEndpoint(c.http, c.endpoint, "/chat/completions", modelcatalog.Compatible)
}
