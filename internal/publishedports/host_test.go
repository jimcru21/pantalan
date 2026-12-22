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
  '-j -t list table inet pantalan_ssh_shared') printf '%s\n' "$NFT_SHARED_TABLE" ;;
  *) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	const ssh = "table inet pantalan_ssh"
	const shared = "table inet pantalan_ssh_shared"
	const customSSH = "The Node has a custom nftables table: pantalan_ssh"
	const customShared = "The Node has a custom nftables table: pantalan_ssh_shared"
	const extraHook = `{"chain":{"name":"forward","type":"filter","hook":"forward","policy":"accept"}},{"rule":`
	const markBeforeDrop = `{"mangle":{"key":{"meta":{"key":"mark"}},"value":42}},{"drop":null}`
	sharedTable := strings.ReplaceAll(sshTable, `"pantalan_ssh"`, `"pantalan_ssh_shared"`)
	sharedTable = strings.ReplaceAll(sharedTable, `_addr"}`, `_addr","flags":["timeout"]}`)
	for _, tc := range []struct{ name, tables, local, shared, want string }{
		{"no jail", "", "", "", ""},
		{"SSH jail", ssh, sshTable, "", ""},
		{"local and shared SSH bans", ssh + "\n" + shared, sshTable, sharedTable, ""},
		{"other table", ssh + "\n" + shared + "\ntable inet operator", sshTable, sharedTable, "The Node has a custom nftables table: operator"},
		{"wrong family", "table bridge pantalan_ssh", "", "", customSSH},
		{"extra hook", ssh, strings.Replace(sshTable, `{"rule":`, extraHook, 1), "", customSSH},
		{"mark before drop", ssh, strings.Replace(sshTable, `{"drop":null}`, markBeforeDrop, 1), "", customSSH},
		{"missing table contents", ssh, `{"nftables":[]}`, "", customSSH},
		{"shared extra hook", ssh + "\n" + shared, sshTable, strings.Replace(sharedTable, `{"rule":`, extraHook, 1), customShared},
		{"shared mark before drop", ssh + "\n" + shared, sshTable, strings.Replace(sharedTable, `{"drop":null}`, markBeforeDrop, 1), customShared},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NFT_TABLES", tc.tables)
			t.Setenv("NFT_SSH_TABLE", tc.local)
			t.Setenv("NFT_SHARED_TABLE", tc.shared)
			if reason, err := nftablesFirewall(t.Context()); reason != tc.want || err != nil {
				t.Fatalf("Docker protection preflight = %q, %v; want %q", reason, err, tc.want)
			}
		})
	}
}
