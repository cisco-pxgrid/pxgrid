/*
Copyright © 2022 NAME HERE <EMAIL ADDRESS>

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/
package cmd

import (
	"bytes"
	"context"
	"crypto/tls"
	"log"
	"math/rand"
	"os"
	"os/signal"
	"sort"
	"syscall"

	"github.com/einarnn/pxgrid-util-go/pxgrid"
	"github.com/einarnn/pxgrid-util-go/stomp"
	"github.com/spf13/cobra"
)

// subscribeTopicCmd represents the subscribeTopic command
var subscribeTopicCmd = &cobra.Command{
	Use:   "subscribeTopic",
	Short: "Subscribe to a pxGrid 2.0 topic and display events",
	Long:  `Subscribe to a pxGrid 2.0 topic and display events.`,
	Run: func(cmd *cobra.Command, args []string) {
		address, _ := cmd.Flags().GetString("address")
		node, _ := cmd.Flags().GetString("node")
		secret, _ := cmd.Flags().GetString("secret")
		service, _ := cmd.Flags().GetString("service")
		topic, _ := cmd.Flags().GetString("topic")
		runSubscribeTopic(address, node, secret, service, topic)
	},
}

func init() {
	rootCmd.AddCommand(subscribeTopicCmd)
	addCommonFlags(subscribeTopicCmd)
	subscribeTopicCmd.Flags().String(
		"service",
		"",
		"Dot-notation service name to lookup",
	)
	subscribeTopicCmd.Flags().String(
		"topic",
		"",
		"Name of topic in service",
	)
	subscribeTopicCmd.MarkFlagRequired("service")
	subscribeTopicCmd.MarkFlagRequired("topic")
}

func runSubscribeTopic(address, node, secret, service, topic string) {
	log.Printf("ISE host          : %v", address)
	log.Printf("pxGrid 2.0 node   : %v", node)
	log.Printf("pxGrid 2.0 secret : %v", secret)
	log.Printf("Service           : %v", service)
	log.Printf("Topic             : %v", topic)

	tlsConfig := &tls.Config{
		InsecureSkipVerify: true,
	}

	// get a service control auth object
	serviceControlAuth := pxgrid.NewServiceControlAuth(
		node,
		tlsConfig,
		pxgrid.WithSecret(secret),
	)

	// get a service control object
	serviceControl := pxgrid.NewServiceControl(address, serviceControlAuth)

	// lookup a service using the new API
	services, err := serviceControl.LookupService(service)
	if err != nil {
		log.Fatalln(err)
	}

	// find the services that have the required topic name and extract
	// the topic value plus pubsub node
	type topic_and_node struct {
		topic      string
		pubsubNode string
	}

	var topicsAndNodes []*topic_and_node
	for _, s := range services {
		props := map[string]string(s.Properties)
		if fullTopic, ok := props[topic]; ok {
			topicsAndNodes = append(topicsAndNodes, &topic_and_node{
				topic:      fullTopic,
				pubsubNode: props["wsPubsubService"],
			})
		}
	}
	if len(topicsAndNodes) == 0 {
		log.Fatalf("no pubsub service for service=%s, topic=%s", service, topic)
	}

	// we can just pick a service and get pubsub details
	pubsubServices, err := serviceControl.LookupService(topicsAndNodes[0].pubsubNode)
	if err != nil {
		log.Fatalln(err)
	}

	// extract list of wsUrl values
	type wsUrl_and_peer struct {
		peerNode string
		wsUrl    string
	}
	var wsUrls_and_peers []*wsUrl_and_peer
	for _, s := range pubsubServices {
		props := map[string]string(s.Properties)
		wsUrls_and_peers = append(wsUrls_and_peers, &wsUrl_and_peer{
			peerNode: s.NodeName,
			wsUrl:    props["wsUrl"],
		})
	}
	sort.Slice(wsUrls_and_peers[:], func(i, j int) bool {
		return wsUrls_and_peers[i].peerNode < wsUrls_and_peers[j].peerNode
	})

	// pick a random broker & peer pair
	randomBroker := wsUrls_and_peers[rand.Intn(len(wsUrls_and_peers))]
	pickedWsUrl := randomBroker.wsUrl
	pickedPeerNode := randomBroker.peerNode

	// need to update PeerNode in control now
	apiControl, err := serviceControl.NewApiControlForPeerNode(pickedPeerNode)
	if err != nil {
		log.Fatalln(err)
	}

	// create a new endpoint
	ep, err := apiControl.NewEndpoint()
	if err != nil {
		log.Fatalln(err)
	}

	// setup subscription
	ep.SubscribeTopic(pickedWsUrl, topicsAndNodes[0].topic)

	// and finally listen
	dataChan := make(chan *pxgrid.EndpointData)
	go dataPrinter(dataChan)
	go listener(ep, dataChan)
	log.Println("created listener & data printer")

	// Setup abort channel
	log.Println("Press <Ctrl-c> to disconnect!")
	abort := make(chan os.Signal, 1)
	signal.Notify(abort, os.Interrupt, syscall.SIGTERM)
	<-abort

	// cleanup
	ep.Disconnect()

	log.Println("closing data channel")
	// close(dataChan)

	log.Println("done!!")

	// sort services predictably by node name
	// sort.Slice(services[:], func(i, j int) bool {
	// 	return services[i].NodeName < services[j].NodeName
	// })

	// display topic and matching pubsub service
	// prettyBytes, err := json.MarshalIndent(services, "", "  ")
	// if err != nil {
	// 	log.Fatalln(err)
	// }
	// fmt.Println(string(prettyBytes))
}

func listener(e *pxgrid.Endpoint, dataChan chan<- *pxgrid.EndpointData) {
	log.Printf("listening...")
	for {
		log.Println("listener: blocking read")
		_, p, err := e.Ws.Read(context.Background())
		if err != nil {
			log.Println("listener: error path!!")
			dataChan <- &pxgrid.EndpointData{Err: err}
			return
		}
		s := stomp.New()
		reader := bytes.NewReader(p)
		err = s.Parse(reader)
		if err != nil {
			dataChan <- &pxgrid.EndpointData{Err: err}
			return
		}
		log.Printf("listener: content = %v", s.Content)
		if len(s.Content) > 0 {
			dataChan <- &pxgrid.EndpointData{Content: s.Content}
			log.Println("listener: data written to channel")
		}
	}
}

func dataPrinter(dataChan <-chan *pxgrid.EndpointData) {
	for data := range dataChan {
		if data.Err == nil {
			log.Println("dataPrinter: Message=\"" + string(data.Content) + "\"")
		} else {
			log.Println(data.Err)
		}
	}
}
