# The variables that tools/cold-start takes reach it when they are on the command line:
#   make cold-start MEMORY="512 1024" ROUNDS=4
.PHONY: cold-start
cold-start:
	@tools/cold-start
