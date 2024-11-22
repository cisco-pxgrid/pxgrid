/*
Copyright © 2021 NAME HERE <EMAIL ADDRESS>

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
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"

	"github.com/einarnn/pxgrid-util-go/pxgrid"
	"github.com/spf13/cobra"
)

// fetchSessionsCmd represents the fetchSessions command
var fetchSessionsCmd = &cobra.Command{
	Use:   "fetchSessions",
	Short: "Fetch sessions from an ISE deployment using pxGrid 2.0",
	Long:  `Fetch sessions from an ISE deployment using pxGrid 2.0`,
	Run: func(cmd *cobra.Command, args []string) {
		address, _ := cmd.Flags().GetString("address")
		node, _ := cmd.Flags().GetString("node")
		secret, _ := cmd.Flags().GetString("secret")
		jqscript, _ := cmd.Flags().GetString("jqscript")
		runFetchSessions(address, node, secret, jqscript)
	},
}

func init() {
	rootCmd.AddCommand(fetchSessionsCmd)
	addCommonFlags(fetchSessionsCmd)
	fetchSessionsCmd.Flags().StringP(
		"jqscript",
		"j",
		"",
		"optionally specify a file containing a jq script to post-process sessions",
	)
}

type Session struct {
	CallingStationId string `json:"callingStationId"`
	State            string `json:"state"`
	CtsSecurityGroup string `json:"ctsSecurityGroup"`
	VirtualNetwork   string `json:"virtualNetwork"`
	Timestamp        string `json:"timestamp"`
}

type SessionLookupResponse struct {
	Sessions []Session `json:"sessions"`
	Sequence string    `json:"sequence,omitempty"`
}

type EmptyRequest struct {
}

func runFetchSessions(address string, node string, secret string, jqscript string) {

	// log.Printf("ISE host          : %v", address)
	// log.Printf("pxGrid 2.0 node   : %v", node)
	// log.Printf("pxGrid 2.0 secret : %v", secret)
	// log.Printf("jq script file    : %v", jqscript)

	// get a service control auth object
	tlsConfig := &tls.Config{
		InsecureSkipVerify: true,
	}
	serviceControlAuth := pxgrid.NewServiceControlAuth(
		node,
		tlsConfig,
		pxgrid.WithSecret(secret),
	)

	// get a service control object
	serviceControl := pxgrid.NewServiceControl(address, serviceControlAuth)

	// lookup a service using the new API
	services, err := serviceControl.LookupService("com.cisco.ise.session")
	if err != nil {
		log.Fatalln(err)
	}

	// extract base url and peer node to use
	restBaseUrl := services[0].Properties["restBaseUrl"]
	apiControl, err := serviceControl.NewApiControlForPeerNode(services[0].NodeName)
	if err != nil {
		log.Fatalln(err)
	}

	// get sessions needs to use the access secret
	getSessionsUrl := restBaseUrl + "/getSessions"
	request := &EmptyRequest{}
	var response interface{}
	err = apiControl.ApiRestRequest(
		getSessionsUrl,
		request,
		&response)
	if err != nil {
		log.Fatalln(err)
	}

	// do big decode for now but into smaller struct
	prettyBytes, err := json.MarshalIndent(response, "", "  ")
	if err != nil {
		log.Fatalln(err)
	}
	fmt.Println(string(prettyBytes))

	// // do big decode for now but into smaller struct
	// defer resp.Body.Close()
	// responseBytes, err := io.ReadAll(resp.Body)
	// if err != nil {
	// 	log.Fatalln(err)
	// }
	// response := &SessionLookupResponse{}
	// err = json.Unmarshal(responseBytes, response)
	// if err != nil {
	// 	log.Fatalln(err)
	// }
	// prettyBytes, err := json.MarshalIndent(response, "", "    ")
	// if err != nil {
	// 	log.Fatalln(err)
	// }
	// fmt.Println(string(prettyBytes))
}
