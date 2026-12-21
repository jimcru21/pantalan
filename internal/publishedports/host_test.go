package publishedports

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNFTablesFirewallWithSSHProtection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	const sshTable = `{"nftables":[
		{"table":{"family":"inet","name":"pantalan_ssh","handle":1}},
		{"set":{"family":"inet","table":"pantalan_ssh","name":"v4","type":"ipv4_addr"}},
		{"set":{"family":"inet","table":"pantalan_ssh","name":"v6","type":"ipv6_addr"}},
		{"chain":{"family":"inet","table":"pantalan_ssh","name":"input","type":"filter","hook":"input","prio":-1,"policy":"accept"}},
		{"rule":{"family":"inet","table":"pantalan_ssh","chain":"input","expr":[{"match":{"op":"==","left":{"payload":{"protocol":"tcp","field":"dport"}},"right":22}},{"match":{"op":"==","left":{"payload":{"protocol":"ip","field":"saddr"}},"right":"@v4"}},{"drop":null}]}},
		{"rule":{"family":"inet","table":"pantalan_ssh","chain":"input","expr":[{"match":{"op":"==","left":{"payload":{"protocol":"tcp","field":"dport"}},"right":22}},{"match":{"op":"==","left":{"payload":{"protocol":"ip6","field":"saddr"}},"right":"@v6"}},{"drop":null}]}}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "nft"), []byte(`#!/bin/sh
case "$*" in
  'list tables') printf '%s\n' "$NFT_TABLES" ;;
  '-j -t list table inet pantalan_ssh') printf '%s\n' "$NFT_SSH_TABLE" ;;
  *) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	const ssh = "table inet pantalan_ssh"
	const customSSH = "The Node has a custom nftables table: pantalan_ssh"
	for _, tc := range []struct{ name, tables, contents, want string }{
		{"no jail", "", "", ""},
		{"SSH jail", ssh, sshTable, ""},
		{"other table", ssh + "\ntable inet operator", sshTable, "The Node has a custom nftables table: operator"},
		{"wrong family", "table bridge pantalan_ssh", "", customSSH},
		{"extra hook", ssh, strings.Replace(sshTable, `{"rule":`, `{"chain":{"name":"forward","type":"filter","hook":"forward","policy":"accept"}},{"rule":`, 1), customSSH},
		{"mark before drop", ssh, strings.Replace(sshTable, `{"drop":null}`, `{"mangle":{"key":{"meta":{"key":"mark"}},"value":42}},{"drop":null}`, 1), customSSH},
		{"missing table contents", ssh, `{"nftables":[]}`, customSSH},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NFT_TABLES", tc.tables)
			t.Setenv("NFT_SSH_TABLE", tc.contents)
			if reason, err := nftablesFirewall(t.Context()); reason != tc.want || err != nil {
				t.Fatalf("Docker protection preflight = %q, %v; want %q", reason, err, tc.want)
			}
		})
	}
}
