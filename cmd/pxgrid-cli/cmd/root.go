/*
Copyright © 2021 Einar Nilsen-Nygaard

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
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/spf13/viper"
)

var cfgFile string

// Centralized declaration of ALL config parameters, but specific commands
// will only populate the parts they use.
type configParams struct {
	address string
	node    string
	service string
	secret  string
	api     string
}

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Use:   "go-sync-app",
	Short: "A CLI tool for various tasks related to pxGrid and session replay",
	Long: `A CLI tool that provides various capabilities to interact with pxGrid
to lookup services, invoke APIs and subscribe to pubsub topics, and to
take sessions from a Redis database and replay them as basic MAB sessions
to an appropriately configured ISE cluster.`,
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		// Bind flags to Viper for global use
		viper.BindPFlags(cmd.PersistentFlags())
	},

	// Uncomment the following line if your bare application
	// has an action associated with it:
	// Run: func(cmd *cobra.Command, args []string) { },
}

// Execute adds all child commands to the root command and sets flags appropriately.
// This is called by main.main(). It only needs to happen once to the rootCmd.
func Execute() {
	cobra.CheckErr(rootCmd.Execute())
}

func addCommonFlags(cmd *cobra.Command) {
	cmd.Flags().StringP(
		"address",
		"a",
		"",
		"FQDN or IP for ISE host",
	)
	cmd.Flags().StringP(
		"node",
		"n",
		"",
		"name of pxGrid 2.0 node",
	)
	cmd.Flags().StringP(
		"secret",
		"s",
		"",
		"secret for pxGrid 2.0 node",
	)
	cmd.MarkFlagRequired("address")
	cmd.MarkFlagRequired("node")
	cmd.MarkFlagRequired("secret")
}

func init() {
	cobra.OnInitialize(initConfig)

	// Here you will define your flags and configuration settings.
	// Cobra supports persistent flags, which, if defined here,
	// will be global for your application.

	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default is $HOME/.go-sync-app.yaml)")

	// Cobra also supports local flags, which will only run
	// when this action is called directly.
	rootCmd.Flags().BoolP("toggle", "t", false, "Help message for toggle")

	// rootCmd.PersistentFlags().StringP(
	// 	"address",
	// 	"a",
	// 	"",
	// 	"FQDN or IP for ISE host",
	// )
	// rootCmd.PersistentFlags().StringP(
	// 	"node",
	// 	"n",
	// 	"",
	// 	"name of pxGrid 2.0 node",
	// )
	// rootCmd.PersistentFlags().StringP(
	// 	"secret",
	// 	"s",
	// 	"",
	// 	"secret for pxGrid 2.0 node",
	// )

	// mandatory flags
	// rootCmd.MarkPersistentFlagRequired("address")
	// rootCmd.MarkPersistentFlagRequired("node")
	// rootCmd.MarkPersistentFlagRequired("secret")

}

// initConfig reads in config file and ENV variables if set.
func initConfig() {
	if cfgFile != "" {
		// Use config file from the flag.
		viper.SetConfigFile(cfgFile)
	} else {
		// Find home directory.
		home, err := os.UserHomeDir()
		cobra.CheckErr(err)

		// Search config in home directory with name ".go-sync-app" (without extension).
		viper.AddConfigPath(home)
		viper.SetConfigType("yaml")
		viper.SetConfigName(".go-sync-app")
	}

	viper.AutomaticEnv() // read in environment variables that match

	// If a config file is found, read it in.
	if err := viper.ReadInConfig(); err == nil {
		fmt.Fprintln(os.Stderr, "Using config file:", viper.ConfigFileUsed())
	}
}
