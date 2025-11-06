package main

import (
	"context"
	"crypto/ecdsa"
	"encoding/hex"
	"fmt"
	"log"
	"math/big"
	"os"

	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

func main() {
	if len(os.Args) < 4 {
		log.Fatalf("Usage: go run deploy.go https://eth-sepolia.g.alchemy.com/v2/bRyaA09oCKOKu7-022BjW 4ffac520efee1eb714ef4d8ee0be58e592ca6fb771a9632f20963d1d65e4e264 ./build/Store_sol_Store.bin")
	}

	rpcURL := os.Args[1]
	privateKeyHex := os.Args[2]
	binPath := os.Args[3]

	// Load compiled contract binary
	bin, err := os.ReadFile(binPath)
	if err != nil {
		log.Fatalf("read bin: %v", err)
	}

	// Connect to network
	client, err := ethclient.Dial(rpcURL)
	if err != nil {
		log.Fatalf("connect: %v", err)
	}
	defer client.Close()

	privateKey, err := crypto.HexToECDSA(privateKeyHex)
	if err != nil {
		log.Fatalf("parse priv key: %v", err)
	}

	publicKey := privateKey.Public()
	publicKeyECDSA, ok := publicKey.(*ecdsa.PublicKey)
	if !ok {
		log.Fatal("cannot assert type: publicKey is not of type *ecdsa.PublicKey")
	}
	fromAddress := crypto.PubkeyToAddress(*publicKeyECDSA)

	nonce, err := client.PendingNonceAt(context.Background(), fromAddress)
	if err != nil {
		log.Fatalf("nonce: %v", err)
	}

	gasPrice, err := client.SuggestGasPrice(context.Background())
	if err != nil {
		log.Fatalf("gas price: %v", err)
	}

	chainID, err := client.NetworkID(context.Background())
	if err != nil {
		log.Fatalf("chain id: %v", err)
	}

	// Prepare transaction
	data, err := hex.DecodeString(string(bin))
	if err != nil {
		log.Fatalf("decode bin: %v", err)
	}

	tx := types.NewContractCreation(nonce, big.NewInt(0), 3_000_000, gasPrice, data)

	signedTx, err := types.SignTx(tx, types.LatestSignerForChainID(chainID), privateKey)
	if err != nil {
		log.Fatalf("sign tx: %v", err)
	}

	err = client.SendTransaction(context.Background(), signedTx)
	if err != nil {
		log.Fatalf("send tx: %v", err)
	}

	fmt.Printf("📤 Deployment TX sent: %s\n", signedTx.Hash().Hex())

	// Wait for mining
	receipt, err := bind.WaitMined(context.Background(), client, signedTx)
	if err != nil {
		log.Fatalf("wait mined: %v", err)
	}

	if receipt.Status == 1 {
		fmt.Printf("✅ Contract deployed successfully at address: %s\n", receipt.ContractAddress.Hex())
	} else {
		fmt.Println("❌ Contract deployment failed!")
	}
}
