set positional-arguments

default:
    @just --list

deploy-check revision:
    @python3 -IB deploy/release.py check "$1"

deploy revision:
    @python3 -IB deploy/release.py deploy "$1"

status:
    @python3 -IB deploy/release.py status

test-deploy:
    @python3 -B -m unittest discover -s tests/ops -p test_deploy.py
