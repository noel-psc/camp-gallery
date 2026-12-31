set positional-arguments

default:
    @just --list

deploy-check revision:
    @python3 -IB deploy/release.py check "$1"

# 获准后更新到远端 main 最新提交，或指定一个主线提交号
deploy *revision:
    @python3 -IB deploy/release.py deploy "$@"

# 只读查看线上版本、最近任务、HTTPS 和远端 main
status:
    @python3 -IB deploy/release.py status

test-deploy:
    @python3 -B -m unittest discover -s tests/ops -p test_deploy.py
