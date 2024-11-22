/*
Copyright © 2022 NAME HERE <EMAIL ADDRESS>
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

// callPxApiCmd represents the callPxApi command
var callPxApiCmd = &cobra.Command{
	Use:   "callPxApi",
	Short: "Call pxGrid APIs given the service and the API name",
	Long: `A simple command to call arbitrary pxGrid APIs as long as they take
no parameters.`,
	Run: func(cmd *cobra.Command, args []string) {
		address, _ := cmd.Flags().GetString("address")
		node, _ := cmd.Flags().GetString("node")
		secret, _ := cmd.Flags().GetString("secret")
		service, _ := cmd.Flags().GetString("service")
		api, _ := cmd.Flags().GetString("api")

		config := &configParams{
			address: address,
			node:    node,
			secret:  secret,
			service: service,
			api:     api,
		}
		runPxApi(config)
	},
}

func init() {
	rootCmd.AddCommand(callPxApiCmd)
	addCommonFlags(callPxApiCmd)
	callPxApiCmd.Flags().String(
		"service",
		"",
		"Dot-notation service name to lookup",
	)
	callPxApiCmd.Flags().String(
		"api",
		"",
		"pxGrid 2.0 API from specified service to call",
	)
	callPxApiCmd.MarkFlagRequired("service")
	callPxApiCmd.MarkFlagRequired("api")
}

func runPxApi(config *configParams) {
	log.Println("Not yet implemented!")
	log.Println(config)

	// get a service control auth object
	tlsConfig := &tls.Config{
		InsecureSkipVerify: true,
	}
	serviceControlAuth := pxgrid.NewServiceControlAuth(
		config.node,
		tlsConfig,
		pxgrid.WithSecret(config.secret),
	)

	// get a service control object
	serviceControl := pxgrid.NewServiceControl(config.address, serviceControlAuth)

	// lookup a service using the new API
	services, err := serviceControl.LookupService(config.service)
	if err != nil {
		log.Fatalln(err)
	}

	// get restBaseUrl and set peer node
	restBaseUrl := services[0].Properties["restBaseUrl"]
	apiControl, err := serviceControl.NewApiControlForPeerNode(services[0].NodeName)
	if err != nil {
		log.Fatalln(err)
	}

	// add on API and call
	finalUrl := restBaseUrl + "/" + config.api
	request := &EmptyRequest{}
	var response interface{}
	err = apiControl.ApiRestRequest(
		finalUrl,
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
}
