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
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"sort"

	"github.com/einarnn/pxgrid-util-go/pxgrid"

	"github.com/spf13/cobra"
)

// lookupServiceCmd represents the lookupService command
var lookupServiceCmd = &cobra.Command{
	Use:   "lookupService",
	Short: "Lookup details of a named pxGrid 2.0 service",
	Long:  `Lookup details of a named pxGrid 2.0 service.`,
	Run: func(cmd *cobra.Command, args []string) {
		address, _ := cmd.Flags().GetString("address")
		node, _ := cmd.Flags().GetString("node")
		secret, _ := cmd.Flags().GetString("secret")
		service, _ := cmd.Flags().GetString("service")
		runLookupService(address, node, secret, service)
	},
}

func init() {
	rootCmd.AddCommand(lookupServiceCmd)
	addCommonFlags(lookupServiceCmd)
	lookupServiceCmd.Flags().String(
		"service",
		"",
		"Dot-notation service name to lookup",
	)
	lookupServiceCmd.MarkFlagRequired("service")
}

func runLookupService(address, node, secret, service string) {
	log.Printf("ISE host          : %v", address)
	log.Printf("pxGrid 2.0 node   : %v", node)
	log.Printf("pxGrid 2.0 secret : %v", secret)
	log.Printf("Service           : %v", service)

	//
	// Create the transport
	//
	// TODO: more complete solution based on example from:
	//
	// https://github.com/cisco-pxgrid/pxgrid-rest-ws
	//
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

	// set services predictably by node name
	sort.Slice(services[:], func(i, j int) bool {
		return services[i].NodeName < services[j].NodeName
	})

	// display services
	prettyBytes, err := json.MarshalIndent(services, "", "  ")
	if err != nil {
		log.Fatalln(err)
	}
	fmt.Println(string(prettyBytes))

	// ------------------------------------------------------------------------
	// Original code

	//
	// Bundle transport into a control class along with input parameters
	//
	// control := pxgrid.NewControl(
	// 	address,
	// 	node,
	// 	tlsConfig,
	// 	pxgrid.WithSecret(secret),
	// )

	// get the session service details
	// services, err := control.ServiceLookup(service)
	// if err != nil {
	// 	log.Fatalln(err)
	// }

	// set services predictably by node name
	// sort.Slice(services[:], func(i, j int) bool {
	// 	return services[i].NodeName < services[j].NodeName
	// })

	// display services
	// prettyBytes, err := json.MarshalIndent(services, "", "  ")
	// if err != nil {
	// 	log.Fatalln(err)
	// }
	// fmt.Println(string(prettyBytes))
}
