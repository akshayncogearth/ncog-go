package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/big"
	"time"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/ethereum/go-ethereum/triedb"
)

type ProofBundle struct {
	BlockNumber  uint64 `json:"blockNumber"`
	BlockHash    string `json:"blockHash"`
	TxIndex      uint64 `json:"txIndex"`
	TxHash       string `json:"txHash"`
	TxRLP        string `json:"txRLP"`
	TxProof      string `json:"txProof"`
	ReceiptRLP   string `json:"receiptRLP"`
	ReceiptProof string `json:"receiptProof"`
	TxRoot       string `json:"txRoot"`
	ReceiptRoot  string `json:"receiptRoot"`
	CustomData   string `json:"customData,omitempty"`
	Timestamp    string `json:"timestamp"`
	ContractAddr string `json:"contractAddress,omitempty"`
}

func main() {
	rpc := flag.String("rpc", "http://127.0.0.1:8545", "RPC endpoint")
	privHex := flag.String("priv", "ac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80", "0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80")
	chainID := flag.Int64("chainid", 1337, "11155111")
	payload := flag.String("payload", "MYCUSTOM:Hello", "Custom payload data to include in transaction")
	waitTimeout := flag.Duration("wait", 2*time.Minute, "Receipt wait timeout")
	contractAddr := flag.String("contract", "", "optional deployed contract address for Store.sol")

	flag.Parse()

	if *privHex == "" {
		log.Fatal("private key is required (--priv)")
	}

	ctx := context.Background()
	client, err := ethclient.DialContext(ctx, *rpc)
	if err != nil {
		log.Fatalf("dial rpc: %v", err)
	}
	defer client.Close()

	privBytes, err := hex.DecodeString(*privHex)
	if err != nil {
		log.Fatalf("invalid priv key hex: %v", err)
	}
	priv, err := crypto.ToECDSA(privBytes)
	if err != nil {
		log.Fatalf("toecdsa: %v", err)
	}
	from := crypto.PubkeyToAddress(priv.PublicKey)
	log.Printf("from: %s\n", from.Hex())

	nonce, err := client.PendingNonceAt(ctx, from)
	if err != nil {
		log.Fatalf("pending nonce: %v", err)
	}
	gasPrice, err := client.SuggestGasPrice(ctx)
	if err != nil {
		log.Fatalf("suggest gas price: %v", err)
	}

	to := common.Address{} // empty means no recipient — custom data only
	data := []byte(*payload)
	if *contractAddr != "" {
	// User provided contract address → use Store.store() ABI call
	to = common.HexToAddress(*contractAddr)
	storeABI, err := abi.JSON(strings.NewReader(`[{"anonymous":false,"inputs":[{"indexed":true,"internalType":"address","name":"sender","type":"address"},{"indexed":false,"internalType":"bytes","name":"data","type":"bytes"}],"name":"Stored","type":"event"},{"inputs":[{"internalType":"bytes","name":"data","type":"bytes"}],"name":"store","outputs":[],"stateMutability":"nonpayable","type":"function"}]`))
	if err != nil {
		log.Fatalf("parse ABI: %v", err)
	}
	data, err = storeABI.Pack("store", []byte(*payload))
	if err != nil {
		log.Fatalf("ABI pack: %v", err)
	}
	log.Printf("sending tx to Store contract: %s\n", to.Hex())
} else {
	// No contract → use raw data payload (original behavior)
	to = common.Address{}
	data = []byte(*payload)
	log.Println("sending raw data transaction")
}
	tx := types.NewTransaction(nonce, to, big.NewInt(0), 200000, gasPrice, data)

	signer := types.LatestSignerForChainID(big.NewInt(*chainID))
	signedTx, err := types.SignTx(tx, signer, priv)
	if err != nil {
		log.Fatalf("sign tx: %v", err)
	}

	if err := client.SendTransaction(ctx, signedTx); err != nil {
		log.Fatalf("send tx: %v", err)
	}
	log.Printf("tx sent: %s\n", signedTx.Hash().Hex())

	// Wait for receipt
	receiptCtx, cancel := context.WithTimeout(ctx, *waitTimeout)
	defer cancel()
	var receipt *types.Receipt
	for {
		receipt, err = client.TransactionReceipt(receiptCtx, signedTx.Hash())
		if err == nil {
			break
		}
		select {
		case <-receiptCtx.Done():
			log.Fatalf("timeout waiting for receipt: %v", receiptCtx.Err())
		default:
			time.Sleep(1 * time.Second)
		}
	}
	log.Printf("tx included in block: %d\n", receipt.BlockNumber.Uint64())

	block, err := client.BlockByNumber(ctx, receipt.BlockNumber)
	if err != nil {
		log.Fatalf("get block: %v", err)
	}

	txProofHex, txRLPHex, txRootHex := buildTxProof(ctx, block, signedTx.Hash())
	receiptProofHex, receiptRLPHex, receiptRootHex := buildReceiptProof(ctx, client, block, signedTx.Hash())

	bundle := ProofBundle{
		BlockNumber:  block.NumberU64(),
		BlockHash:    block.Hash().Hex(),
		TxIndex:      findTxIndex(block, signedTx.Hash()),
		TxHash:       signedTx.Hash().Hex(),
		TxRLP:        txRLPHex,
		TxProof:      txProofHex,
		ReceiptRLP:   receiptRLPHex,
		ReceiptProof: receiptProofHex,
		TxRoot:       txRootHex,
		ReceiptRoot:  receiptRootHex,
		CustomData:   string(data), // include custom payload in output
		Timestamp:    time.Unix(int64(block.Time()), 0).Format(time.RFC3339),
	}

	enc, _ := json.MarshalIndent(bundle, "", "  ")
	fmt.Println(string(enc))
}

func findTxIndex(block *types.Block, txHash common.Hash) uint64 {
	for i, tx := range block.Transactions() {
		if tx.Hash() == txHash {
			return uint64(i)
		}
	}
	log.Fatalf("tx not found in block %d", block.NumberU64())
	return 0
}

func buildTxProof(ctx context.Context, block *types.Block, targetTx common.Hash) (proofHex, rlpHex, rootHex string) {
	memdb := rawdb.NewMemoryDatabase()
	tdb := triedb.NewDatabase(memdb, &triedb.Config{})
	tr := trie.NewEmpty(tdb)

	// Insert txs into trie
	for i, tx := range block.Transactions() {
		rlpTx, err := rlp.EncodeToBytes(tx)
		if err != nil {
			log.Fatalf("rlp tx encode: %v", err)
		}
		key, _ := rlp.EncodeToBytes(uint64(i))
		if err := tr.Update(key, rlpTx); err != nil {
			log.Fatalf("tr.Update: %v", err)
		}
	}

	calcRoot := tr.Hash().Hex()
	if calcRoot != block.Header().TxHash.Hex() {
		log.Printf("warning: calculated txroot != block.TxHash; calc=%s block=%s", calcRoot, block.Header().TxHash.Hex())
	}

	idx := int(findTxIndex(block, targetTx))
	key, _ := rlp.EncodeToBytes(uint64(idx))
	targetTxObj := block.Transactions()[idx]
	rlpTxBytes, _ := rlp.EncodeToBytes(targetTxObj)

	// Build proof
	proofDB := rawdb.NewMemoryDatabase()
	if err := tr.Prove(key, proofDB); err != nil {
		log.Fatalf("prove tx trie: %v", err)
	}

	var nodes [][]byte
	iter := proofDB.NewIterator(nil, nil)
	for iter.Next() {
		nodes = append(nodes, iter.Value())
	}
	iter.Release()

	var buf bytes.Buffer
	if err := rlp.Encode(&buf, nodes); err != nil {
		log.Fatalf("rlp encode proof: %v", err)
	}

	return hex.EncodeToString(buf.Bytes()), hex.EncodeToString(rlpTxBytes), calcRoot
}

func buildReceiptProof(ctx context.Context, client *ethclient.Client, block *types.Block, targetTx common.Hash) (proofHex, rlpHex, rootHex string) {
	memdb := rawdb.NewMemoryDatabase()
	tdb := triedb.NewDatabase(memdb, &triedb.Config{})
	tr := trie.NewEmpty(tdb)

	for i, tx := range block.Transactions() {
		rcpt, err := client.TransactionReceipt(ctx, tx.Hash())
		if err != nil {
			log.Fatalf("get receipt: %v", err)
		}
		rlpRcpt, err := rlp.EncodeToBytes(rcpt)
		if err != nil {
			log.Fatalf("rlp receipt encode: %v", err)
		}
		key, _ := rlp.EncodeToBytes(uint64(i))
		if err := tr.Update(key, rlpRcpt); err != nil {
			log.Fatalf("tr.Update receipt: %v", err)
		}
	}

	calcRoot := tr.Hash().Hex()
	if calcRoot != block.Header().ReceiptHash.Hex() {
		log.Printf("warning: calculated receipt root != block.ReceiptHash; calc=%s block=%s", calcRoot, block.Header().ReceiptHash.Hex())
	}

	idx := int(findTxIndex(block, targetTx))
	key, _ := rlp.EncodeToBytes(uint64(idx))
	rcpt, _ := client.TransactionReceipt(ctx, targetTx)
	rlpRcptBytes, _ := rlp.EncodeToBytes(rcpt)

	proofDB := rawdb.NewMemoryDatabase()
	if err := tr.Prove(key, proofDB); err != nil {
		log.Fatalf("prove receipt trie: %v", err)
	}

	var nodes [][]byte
	iter := proofDB.NewIterator(nil, nil)
	for iter.Next() {
		nodes = append(nodes, iter.Value())
	}
	iter.Release()

	var buf bytes.Buffer
	if err := rlp.Encode(&buf, nodes); err != nil {
		log.Fatalf("rlp encode receipt proof: %v", err)
	}

	return hex.EncodeToString(buf.Bytes()), hex.EncodeToString(rlpRcptBytes), calcRoot
}
