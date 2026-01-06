# pxgrid-util-go

Simple library for working in Go with Cisco ISE's pxGrid integration technology. pxGrid itself is documented in various locations:

- https://www.cisco.com/c/en/us/products/security/pxgrid.html
- https://developer.cisco.com/site/pxgrid/
- https://github.com/cisco-pxgrid/pxgrid-rest-ws/wiki

Sample code and utilities, not just in Go, can be found at:

- https://github.com/cisco-pxgrid/pxgrid-rest-ws
- https://github.com/cisco-pxgrid/python-advanced-examples

## Getting Started

1. Ensure you have Go 1.25 installed:

```
$ go version
go version go1.25.5 darwin/arm64
```

2. Ensure you have "task" installed:

```
# linux
sudo snap install task

# macOS
brew install go-task
```

3. From repository top-level directory, compile `pxgrid-cli`:

```
$ task
task: [pxgrid_cli] go build -o bin/pxgrid-cli ./cmd/pxgrid-cli
```

## Running `pxgrid-cli`

Today the `pxgrid-cli` app only supports pxGrid connections authenticated by nodename + shared secret. The Python package `pxgrid-util` has a script, `create-new-pxgrid-account`, that allows an ISE admin user to allocate a new node and get a shared secret. Please remember to enable password-based accounts for pxGrid in ISE.

### Listen to "sessionTopic"

```
$ task
task: [pxgrid_cli] go build -o bin/pxgrid-cli ./cmd/pxgrid-cli
$ ./bin/pxgrid-cli subscribeTopic -a 192.168.1.8 -n ******* -s **************** --service com.cisco.ise.session --topic sessionTopic
2026/01/06 12:18:29 ISE host          : 192.168.1.8
2026/01/06 12:18:29 pxGrid 2.0 node   : *******
2026/01/06 12:18:29 pxGrid 2.0 secret : ****************
2026/01/06 12:18:29 Service           : com.cisco.ise.session
2026/01/06 12:18:29 Topic             : sessionTopic
2026/01/06 12:18:29 pxgrid.sendRestRequest
2026/01/06 12:18:29   URL     : https://192.168.1.8:8910/pxgrid/control/ServiceLookup
2026/01/06 12:18:29   Address : 192.168.1.8
2026/01/06 12:18:29   Auth    : &{******* **************** 0x140001781e0}
2026/01/06 12:18:29 pxgrid.sendRestRequest
2026/01/06 12:18:29   URL     : https://192.168.1.8:8910/pxgrid/control/ServiceLookup
2026/01/06 12:18:29   Address : 192.168.1.8
2026/01/06 12:18:29   Auth    : &{******* **************** 0x140001781e0}
2026/01/06 12:18:29 pxgrid.sendRestRequest
2026/01/06 12:18:29   URL     : https://192.168.1.8:8910/pxgrid/control/AccessSecret
2026/01/06 12:18:29   Address : 192.168.1.8
2026/01/06 12:18:29   Auth    : &{******* **************** 0x140001781e0}
2026/01/06 12:18:29 subscribing to /topic/com.cisco.ise.session on wss://ise-03.hareshaw.net:8910/pxgrid/ise/pubsub
2026/01/06 12:18:29 ws url        = wss://ise-03.hareshaw.net:8910/pxgrid/ise/pubsub
2026/01/06 12:18:29 node          = *******
2026/01/06 12:18:29 access secret = ****************
2026/01/06 12:18:29 opened websocket to wss://ise-03.hareshaw.net:8910/pxgrid/ise/pubsub
2026/01/06 12:18:29 stomp connect to broker ~ise-pubsub-ise-03
2026/01/06 12:18:29 stomp connect done!
2026/01/06 12:18:29 subscribe done!
2026/01/06 12:18:29 created listener & data printer
2026/01/06 12:18:29 Press <Ctrl-c> to disconnect!
2026/01/06 12:18:29 listening...
2026/01/06 12:18:29 listener: blocking read
2026/01/06 12:18:29 listener: content = []
2026/01/06 12:18:29 listener: blocking read
```
