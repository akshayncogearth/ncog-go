// SPDX-License-Identifier: MIT
pragma solidity ^0.8.0;

contract Store {
    event Stored(address indexed sender, bytes data);

    function store(bytes calldata data) external {
        emit Stored(msg.sender, data);
    }
}
